package sessionmonitor

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/minetake01/pi-nest/backend/internal/model"
)

type Config struct {
	Type     string
	Model    model.Reference
	Interval time.Duration
}

type Options struct {
	Config        Config
	SessionID     string
	ClientFor     func(context.Context, model.Reference) (model.Client, error)
	ReadProjectID func() *string
	ReadTurn      func() (thought string, tools []ToolUse)
	QueryMemory   func(ctx context.Context, projectID, query string, limit int) ([]Candidate, error)
	Decide        func(ctx context.Context, reference model.Reference, body map[string]any) (map[string]any, error)
	Deliver       func(delivery Delivery) bool
	Logger        func(string)
	Timeout       time.Duration
}

// Delivery is one verified supplement the runtime should record and offer to
// the running turn. The monitor supplies the evidence fields; the runtime
// owns the canonical event and the steer queue.
type Delivery struct {
	Phase      Phase
	ModelType  string
	Model      string
	Content    string
	UnitIDs    []string
	DurationMS int64
	Confidence *float64
}

type turn struct {
	id            int
	prompt        string
	ctx           context.Context
	cancel        context.CancelFunc
	delivered     map[string]bool
	lastSignature string
	timer         *time.Timer
	closed        bool
}

// Monitor decides asynchronously whether a running session should receive a
// short, grounded excerpt from Project Memory. It never writes the delivered
// text itself; only fixed labels and verified memory substrings are delivered.
type Monitor struct {
	options Options
	mu      sync.Mutex
	turn    *turn
	nextID  int
	closed  bool
}

func New(options Options) *Monitor {
	if options.Logger == nil {
		options.Logger = func(string) {}
	}
	if options.Timeout <= 0 {
		options.Timeout = 60 * time.Second
	}
	return &Monitor{options: options}
}

func (m *Monitor) StartTurn(prompt string) int {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return 0
	}
	if previous := m.turn; previous != nil {
		previous.closed = true
		previous.cancel()
		if previous.timer != nil {
			previous.timer.Stop()
		}
	}
	m.nextID++
	ctx, cancel := context.WithCancel(context.Background())
	current := &turn{id: m.nextID, prompt: strings.TrimSpace(prompt), ctx: ctx, cancel: cancel, delivered: map[string]bool{}}
	m.turn = current
	m.mu.Unlock()

	if current.prompt != "" {
		go m.run(current, PhaseInitial)
	} else {
		m.schedule(current)
	}
	return current.id
}

func (m *Monitor) EndTurn() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.turn == nil {
		return
	}
	m.turn.closed = true
	m.turn.cancel()
	if m.turn.timer != nil {
		m.turn.timer.Stop()
	}
	m.turn = nil
}

func (m *Monitor) Close() {
	m.mu.Lock()
	m.closed = true
	m.mu.Unlock()
	m.EndTurn()
}

func (m *Monitor) isCurrent(t *turn) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return !m.closed && m.turn == t && !t.closed
}

func (m *Monitor) schedule(t *turn) {
	if !m.isCurrent(t) {
		return
	}
	m.mu.Lock()
	if t.timer != nil {
		t.timer.Stop()
	}
	t.timer = time.AfterFunc(m.options.Config.Interval, func() {
		m.run(t, PhasePeriodic)
	})
	m.mu.Unlock()
}

func (m *Monitor) run(t *turn, phase Phase) {
	if !m.isCurrent(t) {
		return
	}
	defer m.schedule(t)
	started := time.Now()
	thought, tools := m.options.ReadTurn()
	thought = clipTail(strings.TrimSpace(thought), thoughtLimit)
	if len(tools) > recentToolLimit {
		tools = tools[len(tools)-recentToolLimit:]
	}
	signature := thought + "\x00" + mustJSON(tools)
	if phase == PhasePeriodic && signature == t.lastSignature {
		return
	}
	candidates, err := m.findCandidates(t, thought, tools)
	if err != nil {
		if m.isCurrent(t) {
			m.options.Logger(fmt.Sprintf("[session-monitor] %s monitor failed: %v", m.options.Config.Type, err))
		}
		return
	}
	if len(candidates) == 0 {
		t.lastSignature = signature
		return
	}
	var thoughtPointer *string
	if thought != "" {
		thoughtPointer = &thought
	}
	contextValue := ModelContext{
		Phase: phase, UserRequest: t.prompt, Thought: thoughtPointer,
		RecentTools: tools, Workspace: nil, Candidates: candidates,
	}
	plan, err := m.requestPlan(t.ctx, contextValue)
	if err != nil {
		if m.isCurrent(t) {
			m.options.Logger(fmt.Sprintf("[session-monitor] %s monitor failed: %v", m.options.Config.Type, err))
		}
		return
	}
	if len(plan.Selections) == 0 {
		t.lastSignature = signature
		return
	}
	selected := map[string]bool{}
	for _, selection := range plan.Selections {
		known := false
		for _, candidate := range candidates {
			if candidate.UnitID == selection.UnitID {
				known = true
				break
			}
		}
		if !known {
			m.options.Logger(fmt.Sprintf("[session-monitor] supplement refers to unknown memory %s", selection.UnitID))
			return
		}
		selected[selection.UnitID] = true
	}
	content, err := RenderSupplement(plan.Selections, candidates)
	if err != nil {
		m.options.Logger("[session-monitor] " + err.Error())
		return
	}
	if !m.isCurrent(t) {
		return
	}
	unitIDs := make([]string, 0, len(selected))
	for id := range selected {
		unitIDs = append(unitIDs, id)
	}
	sort.Strings(unitIDs)
	if !m.options.Deliver(Delivery{
		Phase:      phase,
		ModelType:  m.options.Config.Type,
		Model:      m.options.Config.Model.ProtocolString(),
		Content:    content,
		UnitIDs:    unitIDs,
		DurationMS: time.Since(started).Milliseconds(),
		Confidence: plan.Confidence,
	}) {
		return
	}
	for id := range selected {
		t.delivered[id] = true
	}
	t.lastSignature = signature
	m.options.Logger(fmt.Sprintf("[session-monitor] delivered %d memory unit(s) (%s)", len(selected), m.options.Config.Type))
}

func (m *Monitor) findCandidates(t *turn, thought string, tools []ToolUse) ([]Candidate, error) {
	parts := make([]string, 0, len(tools)+2)
	parts = append(parts, t.prompt, thought)
	for _, tool := range tools {
		parts = append(parts, strings.TrimSpace(tool.Name+" "+tool.Title))
	}
	query := strings.Join(strings.Fields(strings.Join(parts, "\n")), " ")
	if query == "" {
		return nil, nil
	}
	if utf8.RuneCountInString(query) > 4000 {
		query = string([]rune(query)[:4000])
	}
	if m.options.ReadProjectID == nil {
		return nil, nil
	}
	projectID := m.options.ReadProjectID()
	if projectID == nil {
		return nil, nil
	}
	limit := candidateLimit + len(t.delivered) + 4
	found, err := m.options.QueryMemory(t.ctx, *projectID, query, limit)
	if err != nil {
		return nil, err
	}
	result := make([]Candidate, 0, candidateLimit)
	for _, candidate := range found {
		if t.delivered[candidate.UnitID] {
			continue
		}
		result = append(result, candidate)
		if len(result) == candidateLimit {
			break
		}
	}
	return result, nil
}

func (m *Monitor) requestPlan(ctx context.Context, contextValue ModelContext) (Plan, error) {
	switch m.options.Config.Type {
	case "decision":
		return m.requestDecisionPlan(ctx, contextValue)
	case "llm":
	default:
		return Plan{}, fmt.Errorf("unsupported session monitor type %q", m.options.Config.Type)
	}
	client, err := m.options.ClientFor(ctx, m.options.Config.Model)
	if err != nil {
		return Plan{}, err
	}
	user, err := json.Marshal(contextValue)
	if err != nil {
		return Plan{}, err
	}
	request := model.Request{
		Model:     m.options.Config.Model,
		SessionID: m.options.SessionID,
		System:    llmSystemPrompt,
		Messages: []model.Message{{
			Role: model.RoleUser, Content: []model.Content{model.TextContent(string(user))},
		}},
	}
	runCtx, cancel := context.WithTimeout(ctx, m.options.Timeout)
	defer cancel()
	response, err := model.Complete(runCtx, client, request)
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
	return ValidateExtractionPlan(value, contextValue.Candidates)
}

func (m *Monitor) requestDecisionPlan(ctx context.Context, contextValue ModelContext) (Plan, error) {
	if m.options.Decide == nil {
		return Plan{}, fmt.Errorf("decision monitor is not configured")
	}
	labels := map[string]Candidate{}
	choices := []any{map[string]any{
		"value": "none", "description": "No candidate is clearly and materially useful for the current work. Stay silent.",
	}}
	for index, candidate := range contextValue.Candidates {
		value := fmt.Sprintf("m%d", index+1)
		labels[value] = candidate
		choices = append(choices, map[string]any{"value": value, "description": clip(candidate.Content, 1500)})
	}
	body := map[string]any{
		"model": m.options.Config.Model.Model,
		"input": BuildDecisionInput(contextValue),
		"questions": []any{map[string]any{
			"type": "choice", "name": "supplement",
			"instructions": "Which single candidate memory, if any, would materially help this running coding session right now without repeating what is already known? Prefer none over a weak or generic match. The decision selects a memory; it does not write text.",
			"choices":      choices,
		}},
	}
	runCtx, cancel := context.WithTimeout(ctx, m.options.Timeout)
	defer cancel()
	response, err := m.options.Decide(runCtx, m.options.Config.Model, body)
	if err != nil {
		return Plan{}, err
	}
	answers, ok := response["answers"].([]any)
	if !ok {
		return Plan{}, fmt.Errorf("decisions response has no answers array")
	}
	var answer map[string]any
	for _, raw := range answers {
		record, ok := raw.(map[string]any)
		if ok && record["name"] == "supplement" {
			answer = record
			break
		}
	}
	if answer == nil {
		return Plan{}, fmt.Errorf("decisions response has no supplement answer")
	}
	choice, _ := answer["choice"].(string)
	if answer["type"] != "choice" || choice == "" {
		return Plan{}, fmt.Errorf("supplement answer is not a choice")
	}
	var confidence *float64
	if value, ok := answer["confidence"].(float64); ok && value >= 0 && value <= 1 {
		confidence = &value
	}
	candidate, known := labels[choice]
	if !known {
		if choice != "none" {
			return Plan{}, fmt.Errorf("supplement answer chose unknown option %s", choice)
		}
		return Plan{Confidence: confidence}, nil
	}
	return Plan{
		Selections: []Selection{{UnitID: candidate.UnitID, Quote: candidate.Content}},
		Confidence: confidence,
	}, nil
}

func mustJSON(value any) string {
	data, err := json.Marshal(value)
	if err != nil {
		return "[]"
	}
	return string(data)
}
