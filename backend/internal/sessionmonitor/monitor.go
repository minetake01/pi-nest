package sessionmonitor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/minetake01/pod-harness/backend/internal/model"
)

type Config struct {
	Type     string
	Model    model.Reference
	Interval time.Duration
}

type Options struct {
	Config    Config
	SessionID string
	// Prompt is what the user asked in the turn; empty when it goes on by itself.
	Prompt string
	// Images returns those the user attached to it, as the model takes them, and
	// none for a model that does not look at images. It is asked once.
	Images func(context.Context) []model.Image
	// Ask calls a chat model, Choose a decision model.
	Ask    func(context.Context, model.Request) (*model.Response, error)
	Choose func(context.Context, model.Reference, model.DecisionQuestion) (model.DecisionAnswer, error)
	// QueryMemory searches global memory and, when there is one, the project's.
	QueryMemory func(ctx context.Context, query string, limit int) ([]Candidate, error)
	// Known returns the memories this session was already given or has looked up
	// itself, also in earlier turns. The monitor does not give them again.
	Known func() map[string]bool
	// Deliver says false for a note that the turn did not take.
	Deliver func(Delivery) bool
	Logger  func(string)
}

// Delivery is one supplement the runtime should record and offer to the running
// turn. The runtime owns the canonical event and the steer queue.
type Delivery struct {
	Phase      Phase
	ModelType  string
	Model      string
	Content    string
	UnitIDs    []string
	DurationMS int64
}

// modelTimeout bounds one look at the turn, with all the calls it takes.
const modelTimeout = 60 * time.Second

// Monitor watches one turn and decides beside it whether it needs something from
// memory. A chat model writes what is needed as a short note; a decision model,
// which cannot write, chooses memories that are passed on unchanged.
type Monitor struct {
	options Options
	life    context.Context
	end     context.CancelFunc
	images  []model.Image

	mu      sync.Mutex
	thought string
	tools   []ToolUse
}

// Watch begins at once with what the user asked, and looks again in intervals.
func Watch(options Options) *Monitor {
	m := &Monitor{options: options}
	m.life, m.end = context.WithCancel(context.Background())
	go m.watch()
	return m
}

// Close follows the end of the turn.
func (m *Monitor) Close() { m.end() }

func (m *Monitor) Thought(text string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.thought = clipTail(m.thought+text, thoughtLimit)
}

func (m *Monitor) Used(tool ToolUse) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tools = append(m.tools, tool)
	m.tools = slices.Clone(m.tools[max(0, len(m.tools)-recentToolLimit):])
}

func (m *Monitor) watch() {
	if m.options.Images != nil {
		m.images = m.options.Images(m.life)
	}
	// seen is what the last look that came to an end was at.
	seen, phase := "", PhaseInitial
	if m.options.Prompt == "" {
		phase = PhasePeriodic
	}
	for {
		if phase == PhasePeriodic {
			select {
			case <-m.life.Done():
				return
			case <-time.After(m.options.Config.Interval):
			}
		}
		now := m.now()
		// The turn may have ended just as the interval did.
		if m.life.Err() != nil {
			return
		}
		if signature := mustJSON(now); signature != seen || phase == PhaseInitial {
			err := m.look(now, phase)
			if m.life.Err() != nil {
				return
			}
			if err == nil {
				seen = signature
			} else {
				m.options.Logger(fmt.Sprintf("[session-monitor] %s monitor failed: %v", m.options.Config.Type, err))
			}
		}
		phase = PhasePeriodic
	}
}

// now is what the turn has come to.
func (m *Monitor) now() ModelContext {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := ModelContext{UserRequest: m.options.Prompt, RecentTools: m.tools}
	if thought := strings.TrimSpace(m.thought); thought != "" {
		now.Thought = &thought
	}
	return now
}

func (m *Monitor) look(now ModelContext, phase Phase) error {
	started := time.Now()
	ctx, cancel := context.WithTimeout(m.life, modelTimeout)
	defer cancel()
	var err error
	if now.Candidates, err = m.findCandidates(ctx, now); err != nil || len(now.Candidates) == 0 {
		return err
	}
	plan, err := m.requestPlan(ctx, now)
	if len(m.images) > 0 && model.Refused(err) {
		// The images may be why, and the text alone still tells something.
		m.options.Logger(fmt.Sprintf("[session-monitor] going on without the images: %v", err))
		m.images = nil
		plan, err = m.requestPlan(ctx, now)
	}
	if err != nil || len(plan.Sources) == 0 {
		return err
	}
	// The agent may have looked them up while the model was thinking. A note that
	// also holds something new still goes, as a whole.
	known := m.options.Known()
	if !slices.ContainsFunc(plan.Sources, func(id string) bool { return !known[id] }) {
		return nil
	}
	if ctx.Err() != nil || !m.options.Deliver(Delivery{
		Phase:      phase,
		ModelType:  m.options.Config.Type,
		Model:      m.options.Config.Model.String(),
		Content:    plan.Content,
		UnitIDs:    plan.Sources,
		DurationMS: time.Since(started).Milliseconds(),
	}) {
		return errors.New("the turn did not take the note")
	}
	m.options.Logger(fmt.Sprintf("[session-monitor] delivered %d memory unit(s) (%s)", len(plan.Sources), m.options.Config.Type))
	return nil
}

func (m *Monitor) findCandidates(ctx context.Context, now ModelContext) ([]Candidate, error) {
	query := searchQuery(now)
	if query == "" {
		return nil, nil
	}
	known := m.options.Known()
	found, err := m.options.QueryMemory(ctx, query, min(candidateLimit+len(known), maxMemorySearch))
	if err != nil {
		return nil, err
	}
	found = slices.DeleteFunc(found, func(candidate Candidate) bool { return known[candidate.UnitID] })
	return found[:min(len(found), candidateLimit)], nil
}

// searchQuery is what the turn is about now. Everything thought so far would bury
// it under words that match any memory. The tool calls hardly help to find one.
func searchQuery(now ModelContext) string {
	parts := []string{now.UserRequest}
	if now.Thought != nil {
		thought := []rune(*now.Thought)
		parts = append(parts, string(thought[max(0, len(thought)-thoughtSearched):]))
	}
	query := strings.Join(strings.Fields(strings.Join(parts, "\n")), " ")
	if query == "" {
		// A turn that goes on by itself may have nothing but its tool calls.
		for _, tool := range now.RecentTools {
			parts = append(parts, tool.Name, tool.Title)
		}
		query = strings.Join(strings.Fields(strings.Join(parts, "\n")), " ")
	}
	return string([]rune(query)[:min(utf8.RuneCountInString(query), 4000)])
}

func (m *Monitor) requestPlan(ctx context.Context, contextValue ModelContext) (Plan, error) {
	switch m.options.Config.Type {
	case "decision":
		return m.requestDecisionPlan(ctx, contextValue)
	case "llm":
	default:
		return Plan{}, fmt.Errorf("unsupported session monitor type %q", m.options.Config.Type)
	}
	user, err := json.Marshal(contextValue)
	if err != nil {
		return Plan{}, err
	}
	content := []model.Content{model.TextContent(string(user))}
	if len(m.images) > 0 {
		content = append(content, model.TextContent(attached(len(m.images), "user_request")+":"))
		for _, image := range m.images {
			content = append(content, model.ImageContent(image))
		}
	}
	response, err := m.options.Ask(ctx, model.Request{
		Model:     m.options.Config.Model,
		SessionID: m.options.SessionID,
		System:    llmSystemPrompt,
		Messages:  []model.Message{{Role: model.RoleUser, Content: content}},
	})
	if err != nil {
		return Plan{}, err
	}
	text := ""
	for _, part := range response.Message.Content {
		if part.Type == model.ContentText {
			text += part.Text
		}
	}
	value, err := ExtractJSONObject(text)
	if err != nil {
		return Plan{}, err
	}
	return ReadNote(value, contextValue.Candidates)
}

// requestDecisionPlan asks for one memory at a time, because that is all a
// decision model can answer, until it wants no more.
func (m *Monitor) requestDecisionPlan(ctx context.Context, contextValue ModelContext) (Plan, error) {
	remaining, chosen := slices.Clone(contextValue.Candidates), []Candidate{}
	for len(chosen) < maxChosen && len(remaining) > 0 {
		choices := []model.DecisionChoice{{
			Value: "none", Description: "No candidate is clearly and materially useful for the current work. Stay silent.",
		}}
		for index, candidate := range remaining {
			choices = append(choices, model.DecisionChoice{
				Value: fmt.Sprintf("m%d", index+1), Description: clip(candidate.Content, 1500) + " (said " + day(candidate.StatedAt) + ")",
			})
		}
		input := BuildDecisionInput(contextValue, chosen)
		if count := len(m.images); count == 1 {
			input += "\n\n" + attached(count, "the user request") + " follows."
		} else if count > 1 {
			input += "\n\n" + attached(count, "the user request") + " follow."
		}
		answer, err := m.options.Choose(ctx, m.options.Config.Model, model.DecisionQuestion{
			Input:        input,
			Images:       m.images,
			Instructions: decisionInstructions,
			Choices:      choices,
		})
		if err != nil {
			return Plan{}, err
		}
		index := slices.IndexFunc(choices, func(choice model.DecisionChoice) bool { return choice.Value == answer.Choice }) - 1
		if index < 0 {
			break
		}
		chosen = append(chosen, remaining[index])
		remaining = slices.Delete(remaining, index, index+1)
	}
	if len(chosen) == 0 {
		return Plan{}, nil
	}
	return quoteMemories(chosen), nil
}

func attached(count int, to string) string {
	if count == 1 {
		return "The image attached to " + to
	}
	return fmt.Sprintf("The %d images attached to %s", count, to)
}

func mustJSON(value any) string {
	data, err := json.Marshal(value)
	if err != nil {
		return "[]"
	}
	return string(data)
}
