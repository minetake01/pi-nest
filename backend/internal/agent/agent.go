package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/minetake01/pi-nest/backend/internal/approval"
	"github.com/minetake01/pi-nest/backend/internal/model"
	"github.com/minetake01/pi-nest/backend/internal/snapshot"
	"github.com/minetake01/pi-nest/backend/internal/spill"
	"github.com/minetake01/pi-nest/backend/internal/tools"
)

type EventKind string

const (
	EventUserMessage      EventKind = "user_message"
	EventThought          EventKind = "thought"
	EventAssistantMessage EventKind = "assistant_message"
	EventToolCall         EventKind = "tool_call"
	EventToolResult       EventKind = "tool_result"
	EventRetry            EventKind = "retry"
	EventTurnUsage        EventKind = "turn_usage"
	EventPermission       EventKind = "permission"
	EventCompaction       EventKind = "compaction"
)

type Event struct {
	Kind       EventKind
	Text       string
	Images     []model.Image
	ToolCallID string
	ToolName   string
	ToolInput  json.RawMessage
	ToolStatus string
	Usage      *model.Usage
	Model      string
	RequestID  string
	Title      string
	Command    string
	Decision   string
	DecidedBy  string
	Reason     string
	// Attempt and DelayMS say which try a retry event follows and how long it
	// waited.
	Attempt int
	DelayMS int64
	// Outcome is how the call came to its end, for the record that wants the
	// facts apart from the words.
	Outcome *tools.Outcome
	// Ran is when a tool ran; nil when it never did.
	Ran *Span
	// Call measures the model call a usage event is about.
	Call *CallMeasure
}

// Span is a stretch of time in which something ran.
type Span struct {
	StartedAt time.Time
	Duration  time.Duration
}

// CallMeasure is one answered model call. The failed tries before it and the
// waits between them are not in its span.
type CallMeasure struct {
	Span
	// FirstToken is how long the first output took; nil when none came.
	FirstToken *time.Duration
	Turn       int
	// Account is the subscription login that answered.
	Account string
}

type StreamNotification struct {
	Kind       string
	Text       string
	ToolCallID string
	ToolName   string
	ToolStatus string
}

type Sink interface {
	Record(ctx context.Context, session *Session, event Event) error
	Stream(ctx context.Context, session *Session, notification StreamNotification) error
}

type Options struct {
	Sessions     *SessionStore
	Snapshots    *snapshot.Store
	Tools        *tools.Registry
	ClientFor    func(context.Context, model.Reference) (model.Client, error)
	Approval     approval.Authorizer
	Sink         Sink
	SystemPrompt func(*Session) (string, error)
	// Supplements are reference texts for the next model call. Nobody said them,
	// so they are no user message in the event log; whoever offers them records
	// them.
	Supplements func(session *Session) []string
	Steer       func(session *Session) []model.Message
	// SteerPending reports whether something waits that the final answer has not
	// seen and that needs one, such as the person's words; the turn then takes
	// another step instead of ending.
	SteerPending func() bool
	// Limits says what a model can take; nil means that nothing is known.
	Limits func(model.Reference) *model.Capabilities
	// Price says what a model costs; a nil price is unknown or not charged.
	Price func(model.Reference) *model.Price
	// Retry paces the retries of one model call. nil means the defaults.
	Retry *RetryPolicy
	// Spills keeps oversized tool results on disk. nil says the node keeps
	// none, and every result is answered in full.
	Spills *spill.Store
	// Jobs answers for the commands that outlived their calls. nil says a
	// timed-out command is killed instead of left running.
	Jobs tools.BackgroundJobs
}

type Agent struct {
	options Options
}

func NewAgent(options Options) (*Agent, error) {
	if options.Sessions == nil {
		return nil, fmt.Errorf("agent requires a session store")
	}
	if options.Snapshots == nil {
		return nil, fmt.Errorf("agent requires a snapshot store")
	}
	if options.Tools == nil {
		return nil, fmt.Errorf("agent requires a tool registry")
	}
	if options.ClientFor == nil {
		return nil, fmt.Errorf("agent requires a model client factory")
	}
	return &Agent{options: options}, nil
}

func (a *Agent) RunTurn(ctx context.Context, session *Session, input model.Message) (model.StopReason, error) {
	if session == nil {
		return "", fmt.Errorf("session is required")
	}
	if input.Role == "" {
		input.Role = model.RoleUser
	}
	if input.Role != model.RoleUser {
		return "", fmt.Errorf("turn input must be a user message, got %q", input.Role)
	}
	if limits := a.limits(session); limits != nil && !limits.Images && slices.ContainsFunc(input.Content, func(part model.Content) bool { return part.Type == model.ContentImage }) {
		return "", fmt.Errorf("model %s cannot see images", session.Model.ProtocolString())
	}
	return a.turn(ctx, session, &input)
}

// Resume goes on without a word from the person: what Supplements offers is
// what the model answers.
func (a *Agent) Resume(ctx context.Context, session *Session) (model.StopReason, error) {
	if session == nil {
		return "", fmt.Errorf("session is required")
	}
	return a.turn(ctx, session, nil)
}

func (a *Agent) turn(ctx context.Context, session *Session, input *model.Message) (model.StopReason, error) {
	if session.Reads == nil {
		session.Reads = map[string]tools.ReadRecord{}
	}
	if err := a.repairOpenCalls(ctx, session); err != nil {
		return "", err
	}
	session.Status = "active"
	session.UpdatedAt = time.Now().UTC()
	if input != nil {
		session.Turn++
		if err := a.addUserMessage(ctx, session, *input); err != nil {
			a.finishSession(session)
			return "", err
		}
	}
	if err := a.options.Sessions.Save(session); err != nil {
		a.finishSession(session)
		return "", err
	}

	stopReason, err := a.run(ctx, session)
	a.finishSession(session)
	if saveErr := a.options.Sessions.Save(session); saveErr != nil && err == nil {
		err = saveErr
	}
	if err != nil {
		if ctx.Err() != nil {
			return model.StopCancelled, nil
		}
		return "", err
	}
	return stopReason, nil
}

// repairOpenCalls answers the calls a stopped node left unanswered. The node
// records each result as it happens, so a call without one means the node
// died in between: the answer says so, because the model has to know that
// an effect may have happened and check before it relies on anything.
func (a *Agent) repairOpenCalls(ctx context.Context, session *Session) error {
	answered := map[string]bool{}
	for _, message := range session.Messages {
		for _, part := range message.Content {
			if part.ToolResult != nil {
				answered[part.ToolResult.ToolCallID] = true
			}
		}
	}
	open := make([]model.ToolCall, 0)
	for _, message := range session.Messages {
		for _, part := range message.Content {
			if part.ToolCall != nil && part.ToolCall.ID != "" && !answered[part.ToolCall.ID] {
				open = append(open, *part.ToolCall)
			}
		}
	}
	for _, call := range open {
		if err := a.answerToolCall(ctx, session, call, toolAnswer{Result: tools.Result{
			Text:    "PiNest was stopped before this call's result was recorded, so its outcome is unknown. If it could have changed anything, check the current state before you repeat it.",
			IsError: true,
		}}, "unknown"); err != nil {
			return err
		}
	}
	return nil
}

func (a *Agent) run(ctx context.Context, session *Session) (model.StopReason, error) {
	environment := &tools.Environment{
		Cwd:       session.Cwd,
		ReadState: tools.NewReadStateFromRecords(session.Reads),
		ProjectID: session.ProjectID,
		SessionID: session.SessionID,
		Spills:    a.options.Spills,
		Jobs:      a.options.Jobs,
	}
	recoveries := 0
	for {
		if a.options.Supplements != nil {
			for _, text := range a.options.Supplements(session) {
				session.Messages = append(session.Messages, model.Message{
					Role: model.RoleUser, Content: []model.Content{model.TextContent(text)},
				})
			}
		}
		if a.options.Steer != nil {
			for _, steered := range a.options.Steer(session) {
				if steered.Role == "" {
					steered.Role = model.RoleUser
				}
				if err := a.addUserMessage(ctx, session, steered); err != nil {
					return "", err
				}
			}
		}
		request, limits, err := a.request(session)
		if err != nil {
			return "", err
		}
		compacted, err := a.compactIfFull(ctx, session, request, limits)
		if err != nil {
			return "", err
		}
		if compacted {
			if request, _, err = a.request(session); err != nil {
				return "", err
			}
		}
		response, measured, err := a.call(ctx, session, request, true)
		if err == nil && response.StopReason == model.StopMaxTokens && stoppedByContext(session, request, response, limits) {
			// The provider ended the call because the input reached the
			// window, not because the answer ran out of output room.
			err = &model.OverflowError{Err: fmt.Errorf("the model stopped with its context window full")}
		}
		if err != nil {
			if model.IsOverflow(err) && recoveries < maxOverflowRecoveries {
				recoveries++
				if recordErr := a.record(ctx, session, Event{
					Kind:    EventRetry,
					Text:    fmt.Sprintf("The model refused the request as too large for its context: %v. The conversation is being compacted and the call will be tried again.", err),
					Attempt: recoveries,
				}); recordErr != nil {
					return "", recordErr
				}
				recovered, compactErr := a.recoverOverflow(ctx, session, request, limits)
				if compactErr != nil {
					return "", compactErr
				}
				if recovered {
					continue
				}
			}
			return "", err
		}
		session.Messages = append(session.Messages, response.Message)
		session.MeasuredTokens, session.MeasuredMessages = response.Usage.TotalTokens, len(session.Messages)
		if err := a.recordResponse(ctx, session, response, measured); err != nil {
			return "", err
		}
		if err := a.options.Sessions.Save(session); err != nil {
			return "", err
		}

		calls := toolCalls(response.Message)
		if len(calls) == 0 {
			if a.options.SteerPending != nil && a.options.SteerPending() {
				continue
			}
			return response.StopReason, nil
		}
		if response.StopReason == model.StopMaxTokens {
			// The output limit cut the answer before its calls were complete.
			if err := a.refuseTruncatedCalls(ctx, session, calls); err != nil {
				return "", err
			}
			continue
		}
		for index := range calls {
			if calls[index].ID == "" {
				calls[index].ID = fmt.Sprintf("call-%d-%d", session.Turn, len(session.Messages))
			}
			if err := a.record(ctx, session, Event{
				Kind:       EventToolCall,
				ToolCallID: calls[index].ID,
				ToolName:   calls[index].Name,
				ToolInput:  calls[index].Arguments,
			}); err != nil {
				return "", err
			}
		}
		// The permissions are settled one by one, in the order the model wrote
		// them, before anything runs: a call that may run beside its siblings
		// still needs its own answer first.
		allowed := make([]bool, len(calls))
		results := make([]toolAnswer, len(calls))
		for index, call := range calls {
			allowed[index] = ctx.Err() == nil
			if tool, ok := a.options.Tools.Get(call.Name); ok && allowed[index] {
				if candidate, ok := tool.(tools.ApprovalCandidate); ok {
					permission, needsApproval := candidate.ApprovalRequest(call)
					if needsApproval {
						permission.RequestID = call.ID
						permission.SessionID = session.SessionID
						permission.Cwd = session.Cwd
						authorization, authorizeErr := a.authorize(ctx, permission)
						if authorizeErr != nil {
							results[index].Result = tools.Result{Text: fmt.Sprintf("The call was not run, because asking for approval failed: %v", authorizeErr), IsError: true}
							allowed[index] = false
							continue
						}
						if err := a.recordPermission(ctx, session, permission, authorization); err != nil {
							return "", err
						}
						if authorization.Decision != approval.DecisionAllowOnce {
							allowed[index] = false
							// A turn cancelled while the question was open is no
							// rejection; runCalls answers it as cancelled.
							if ctx.Err() == nil {
								results[index].Result = tools.Result{Text: refusal(authorization), IsError: true}
							}
						}
					}
				}
			}
		}
		if err := a.runCalls(ctx, session, calls, results, allowed, environment); err != nil {
			return "", err
		}
	}
}

// runCalls executes the calls and answers every one of them. The calls that
// promised they can run beside their siblings and are allowed run side by
// side; the rest runs alone. The results are answered in the order the model
// wrote the calls, whatever finished first.
func (a *Agent) runCalls(ctx context.Context, session *Session, calls []model.ToolCall, results []toolAnswer, allowed []bool, environment *tools.Environment) error {
	for _, run := range planRuns(calls, allowed, a.options.Tools) {
		if ctx.Err() == nil && allowed[run[0]] {
			if len(run) == 1 {
				results[run[0]] = a.executeCall(ctx, calls[run[0]], environment)
			} else {
				for index, result := range a.executeRun(ctx, calls[run[0]:run[len(run)-1]+1], environment) {
					results[run[index]] = result
				}
			}
		}
		for _, index := range run {
			session.Reads = environment.ReadState.Records()
			status := "completed"
			if ctx.Err() != nil {
				// Providers refuse a history whose tool calls have no result,
				// so a stopped turn still answers every call it made.
				status = "cancelled"
				if results[index].Text == "" {
					text := "The turn was cancelled before this call ran."
					if results[index].Ran != nil {
						text = "The turn was cancelled while this call ran, so it may have taken effect."
					}
					results[index].Result = tools.Result{Text: text, IsError: true}
				}
			} else if results[index].IsError {
				status = "failed"
			}
			if err := a.answerToolCall(ctx, session, calls[index], results[index], status); err != nil {
				return err
			}
		}
	}
	return nil
}

// answerToolCall appends a call's result to the session and records it. The
// status is what the event and the live stream say the call came to.
func (a *Agent) answerToolCall(ctx context.Context, session *Session, call model.ToolCall, result toolAnswer, status string) error {
	event := Event{
		Kind:       EventToolResult,
		ToolCallID: call.ID,
		ToolName:   call.Name,
		ToolStatus: status,
		Text:       result.Text,
		Images:     result.Images,
		Outcome:    result.Outcome,
		Ran:        result.Ran,
	}
	session.Messages = append(session.Messages, model.Message{
		Role: model.RoleTool,
		Content: []model.Content{
			model.ToolResultContent(model.ToolResult{
				ToolCallID: call.ID,
				Name:       call.Name,
				Text:       result.Text,
				Images:     result.Images,
				IsError:    result.IsError,
			}),
		},
	})
	for index := range result.Images {
		if err := a.storeImage(&result.Images[index]); err != nil {
			return err
		}
	}
	if err := a.record(ctx, session, event); err != nil {
		return err
	}
	if err := a.stream(ctx, session, StreamNotification{
		Kind:       "tool_update",
		ToolCallID: call.ID,
		ToolName:   call.Name,
		ToolStatus: status,
	}); err != nil {
		return err
	}
	return a.options.Sessions.Save(session)
}

// call makes one model call, retrying the temporary failures, and records what
// it was given and answered. A summary is not streamed to the GUI, and its
// retries stay out of the record: it is not part of the conversation.
func (a *Agent) call(ctx context.Context, session *Session, request model.Request, live bool) (*model.Response, *CallMeasure, error) {
	if err := a.recordCall(session, request); err != nil {
		return nil, nil, err
	}
	client, err := a.options.ClientFor(ctx, session.Model)
	if err != nil {
		return nil, nil, err
	}
	var response *model.Response
	var measured *CallMeasure
	policy := defaultRetry
	if a.options.Retry != nil {
		policy = *a.options.Retry
	}
	for attempt := 0; ; attempt++ {
		response, measured, err = a.attempt(ctx, session, client, request, live)
		if err == nil || ctx.Err() != nil {
			break
		}
		if attempt == policy.MaxRetries || model.ClassifyFailure(err) != model.FailureRetryable {
			break
		}
		delay := retryDelay(policy, attempt+1)
		if live {
			if recordErr := a.recordRetry(ctx, session, attempt, delay, err); recordErr != nil {
				return nil, nil, recordErr
			}
		}
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		}
	}
	if err != nil {
		if model.ClassifyFailure(err) == model.FailureOverflow {
			// The caller recovers from a refused context by compacting, so
			// the failure is marked however the provider worded it.
			err = &model.OverflowError{Err: err}
		}
		return nil, nil, err
	}
	if err := a.recordAnswer(session, response); err != nil {
		return nil, nil, err
	}
	return response, measured, nil
}

// attempt makes one model call and consumes its stream. A live call forwards
// the deltas to the sink; a summary call only assembles the answer.
func (a *Agent) attempt(ctx context.Context, session *Session, client model.Client, request model.Request, live bool) (*model.Response, *CallMeasure, error) {
	started := time.Now()
	stream, err := client.Stream(ctx, request)
	if err != nil {
		return nil, nil, err
	}
	measured := &CallMeasure{Turn: session.Turn}
	response, err := a.consumeStream(ctx, session, stream, live, func() {
		if measured.FirstToken == nil {
			took := time.Since(started)
			measured.FirstToken = &took
		}
	})
	if err != nil {
		return nil, nil, err
	}
	measured.Span = Span{StartedAt: started, Duration: time.Since(started)}
	measured.Account = response.Account
	return response, measured, nil
}

func (a *Agent) authorize(ctx context.Context, request approval.Request) (approval.Result, error) {
	if a.options.Approval == nil {
		return approval.Result{
			Decision:  approval.DecisionCancelled,
			DecidedBy: "gate",
			Reason:    "approval gate is unavailable",
		}, nil
	}
	return a.options.Approval.Authorize(ctx, request)
}

// refusal tells the model who refused a call, because that decides what it
// does next: a person's no is about the effect, not about the wording.
func refusal(result approval.Result) string {
	if result.DecidedBy == "user" && result.Decision == approval.DecisionRejectOnce {
		return "Rejected by the user, so the call was not run. Do not try to reach the same effect another way. Continue with what does not need it, or explain why you need it and ask."
	}
	reason := result.Reason
	if reason == "" {
		reason = "no approval was given"
	}
	return fmt.Sprintf("Rejected without an answer from the user, so the call was not run: %s. Continue with what does not need it, and say what is left undone.", reason)
}

func (a *Agent) recordPermission(ctx context.Context, session *Session, request approval.Request, result approval.Result) error {
	decision := "cancelled"
	switch result.Decision {
	case approval.DecisionAllowOnce:
		decision = "allow"
	case approval.DecisionRejectOnce:
		decision = "reject"
	}
	return a.record(ctx, session, Event{
		Kind:      EventPermission,
		RequestID: request.RequestID,
		ToolName:  request.ToolName,
		Title:     request.Title,
		Command:   request.Command,
		Decision:  decision,
		DecidedBy: result.DecidedBy,
		Reason:    result.Reason,
	})
}

// consumeStream calls produced for every piece of output that arrives.
func (a *Agent) consumeStream(ctx context.Context, session *Session, stream <-chan model.StreamEvent, live bool, produced func()) (*model.Response, error) {
	var response *model.Response
	idle := time.NewTimer(streamIdleTimeout)
	defer idle.Stop()
	for {
		select {
		case event, ok := <-stream:
			if !ok {
				if response == nil {
					return nil, fmt.Errorf("model stream ended without a response")
				}
				return response, nil
			}
			if !idle.Stop() {
				select {
				case <-idle.C:
				default:
				}
			}
			idle.Reset(streamIdleTimeout)
			switch event.Type {
			case model.EventThinkingDelta, model.EventTextDelta, model.EventToolCallStart, model.EventToolCallDelta:
				produced()
			}
			switch event.Type {
			case model.EventThinkingDelta:
				if live {
					if err := a.stream(ctx, session, StreamNotification{Kind: "thought", Text: event.Text}); err != nil {
						return nil, err
					}
				}
			case model.EventTextDelta:
				if live {
					if err := a.stream(ctx, session, StreamNotification{Kind: "text", Text: event.Text}); err != nil {
						return nil, err
					}
				}
			case model.EventToolCallStart:
				if live {
					if err := a.stream(ctx, session, StreamNotification{
						Kind:       "tool_start",
						ToolCallID: event.ToolCallID,
						ToolName:   event.ToolName,
					}); err != nil {
						return nil, err
					}
				}
			case model.EventError:
				if event.Err == nil {
					return nil, fmt.Errorf("model stream failed")
				}
				return nil, event.Err
			case model.EventDone:
				if event.Response != nil {
					response = event.Response
				}
			}
		case <-idle.C:
			return nil, fmt.Errorf("model stream timed out after %s without an event", streamIdleTimeout)
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func (a *Agent) recordResponse(ctx context.Context, session *Session, response *model.Response, measured *CallMeasure) error {
	textParts := make([]string, 0)
	for _, content := range response.Message.Content {
		switch content.Type {
		case model.ContentThinking:
			if content.Thinking == "" {
				continue
			}
			if err := a.record(ctx, session, Event{Kind: EventThought, Text: content.Thinking}); err != nil {
				return err
			}
		case model.ContentText:
			if content.Text != "" {
				textParts = append(textParts, content.Text)
			}
		}
	}
	if len(textParts) > 0 {
		text := joinTextContent(textParts)
		images := shownImages(text, session.Cwd)
		for index := range images {
			if err := a.storeImage(&images[index]); err != nil {
				return err
			}
		}
		if err := a.record(ctx, session, Event{Kind: EventAssistantMessage, Text: text, Images: images}); err != nil {
			return err
		}
	}
	return a.recordUsage(ctx, session, response, measured)
}

func (a *Agent) recordUsage(ctx context.Context, session *Session, response *model.Response, measured *CallMeasure) error {
	usage := response.Usage
	if a.options.Price != nil {
		if price := a.options.Price(response.Model); price != nil {
			cost := price.Cost(usage)
			usage.CostUSD = &cost
		}
	}
	return a.record(ctx, session, Event{
		Kind:  EventTurnUsage,
		Model: response.Model.String(),
		Usage: &usage,
		Call:  measured,
	})
}

// record outlives a cancelled turn: what already happened stays in the log.
func (a *Agent) record(ctx context.Context, session *Session, event Event) error {
	if a.options.Sink == nil {
		return nil
	}
	return a.options.Sink.Record(context.WithoutCancel(ctx), session, event)
}

func (a *Agent) stream(ctx context.Context, session *Session, notification StreamNotification) error {
	if a.options.Sink == nil {
		return nil
	}
	return a.options.Sink.Stream(ctx, session, notification)
}

func (a *Agent) finishSession(session *Session) {
	session.Status = "idle"
	session.UpdatedAt = time.Now().UTC()
}

func toolCalls(message model.Message) []model.ToolCall {
	calls := make([]model.ToolCall, 0)
	for _, content := range message.Content {
		if content.Type == model.ContentToolCall && content.ToolCall != nil {
			call := *content.ToolCall
			if len(call.Arguments) == 0 {
				call.Arguments = json.RawMessage("{}")
			}
			calls = append(calls, call)
		}
	}
	return calls
}

func (a *Agent) addUserMessage(ctx context.Context, session *Session, message model.Message) error {
	event := Event{Kind: EventUserMessage, Text: joinText(message.Content)}
	for _, part := range message.Content {
		if part.Type == model.ContentImage && part.Image != nil {
			if err := a.storeImage(part.Image); err != nil {
				return err
			}
			event.Images = append(event.Images, *part.Image)
		}
	}
	session.Messages = append(session.Messages, message)
	return a.record(ctx, session, event)
}

func joinText(content []model.Content) string {
	parts := make([]string, 0)
	for _, part := range content {
		if part.Type == model.ContentText && part.Text != "" {
			parts = append(parts, part.Text)
		}
	}
	return joinTextContent(parts)
}

func joinTextContent(parts []string) string {
	result := ""
	for index, part := range parts {
		if index > 0 {
			result += "\n"
		}
		result += part
	}
	return result
}
