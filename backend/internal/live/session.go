package live

import (
	"context"
	"errors"
	"maps"
	"slices"
	"sync"

	"github.com/minetake01/pod-harness/backend/internal/agent"
	"github.com/minetake01/pod-harness/backend/internal/domain"
	"github.com/minetake01/pod-harness/backend/internal/harness"
	"github.com/minetake01/pod-harness/backend/internal/jobs"
	"github.com/minetake01/pod-harness/backend/internal/model"
	"github.com/minetake01/pod-harness/backend/internal/sessionmonitor"
	"github.com/minetake01/pod-harness/backend/internal/tools"
)

// notTheUser opens a text that rides as a user message although the user did
// not say it: the model reads whose words it is looking at.
const notTheUser = "Added automatically by Pod Harness, not written by the user:\n"

// Session is a session that is in use, with what waits for its model.
type Session struct {
	ID       string
	recorder *Recorder

	mu sync.Mutex
	// session belongs to the turn while one runs.
	session *agent.Session
	// seen is a copy for others to read meanwhile, as of the last event. It
	// shares the messages, which only grow.
	seen    agent.Session
	running bool
	cancel  context.CancelFunc
	steer   []string
	// supplements are the monitor's notes and the skill a command loaded. They
	// ride along with the next step but never cause one.
	supplements []agent.Supplement
	steerable   bool
	// ended are the jobs whose end the model has not read of. They cause a step,
	// and a turn when none is running.
	ended []jobs.Ended
	// woken says that the running turn began with such an end, until the model
	// is told.
	woken bool
	// quiet says that the last turn was stopped or failed, so that nothing but
	// the user starts the next.
	quiet bool

	// The monitor lives for one turn, so a changed setting applies to the next.
	monitor *sessionmonitor.Monitor
	// known are the memories the Session Monitor has already given this session
	// and those its agent looked up, in this turn or an earlier one.
	known map[string]bool
}

// NewSession takes a stored session into use. known are the memories that it was
// given or looked up before.
func NewSession(session *agent.Session, recorder *Recorder, known map[string]bool) *Session {
	return &Session{ID: session.SessionID, session: session, recorder: recorder, known: known}
}

// Record adds an event to what happened in the session.
func (s *Session) Record(ctx context.Context, actor, kind string, payload any) error {
	return s.recorder.Append(ctx, actor, kind, payload)
}

// View is the session as others may read it at any time.
func (s *Session) View() *agent.Session {
	s.mu.Lock()
	defer s.mu.Unlock()
	view := s.seen
	if !s.running {
		view = *s.session
	}
	return &view
}

// Owned is the session itself, for the turn that runs.
func (s *Session) Owned() *agent.Session { return s.session }

// Change edits what the next turn runs with. It keeps nothing of an edit that
// failed.
func (s *Session) Change(edit func(*agent.Session) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running {
		return errors.New("ターンが動いている間は、モデルと思考の設定を変えられません")
	}
	changed := *s.session
	if err := edit(&changed); err != nil {
		return err
	}
	*s.session = changed
	return nil
}

// Cancel stops the running turn, if there is one.
func (s *Session) Cancel() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancel != nil {
		s.cancel()
	}
}

// Steer hands the running turn something the person says meanwhile. It says
// false when no turn would read it.
func (s *Session) Steer(text string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.steerable {
		s.steer = append(s.steer, text)
	}
	return s.steerable
}

// RefuseSteering is for a turn that asks the model nothing it could answer.
func (s *Session) RefuseSteering() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.steerable = false
}

// TakeSteering returns what the person has said meanwhile.
func (s *Session) TakeSteering() []model.Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	messages := make([]model.Message, 0, len(s.steer))
	for _, text := range s.steer {
		messages = append(messages, model.Message{Role: model.RoleUser, Content: []model.Content{model.TextContent(text)}})
	}
	s.steer = nil
	return messages
}

// GoesOn says whether the turn needs another step for what waits. Nothing waiting
// means that it is ending: later words are refused rather than accepted when
// nobody will read them.
func (s *Session) GoesOn() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.steerable = len(s.steer) > 0 || s.newsToAnswer()
	return s.steerable
}

// AddSkill gives the next step the skill a command named.
func (s *Session) AddSkill(text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.supplements = append([]agent.Supplement{{Origin: model.OriginSkill, Text: text}}, s.supplements...)
}

// TakeSupplements hands over what the next model call reads besides what the
// user said.
func (s *Session) TakeSupplements() []agent.Supplement {
	s.mu.Lock()
	defer s.mu.Unlock()
	added := s.supplements
	for _, ended := range s.news() {
		added = append(added, agent.Supplement{Origin: model.OriginJob, Text: notTheUser + ended.Text})
	}
	if s.woken && len(added) > 0 {
		added[len(added)-1].Text += "\n\nThe user has not sent a new message. Continue the work that was waiting for this. If none was, only tell the user briefly how it ended."
	}
	s.supplements, s.ended, s.woken = nil, nil, false
	return added
}

// news drops what the session has learned by itself and returns the rest. The
// caller holds s.mu.
func (s *Session) news() []jobs.Ended {
	unknown := s.ended[:0]
	for _, ended := range s.ended {
		if !ended.Known() {
			unknown = append(unknown, ended)
		}
	}
	s.ended = unknown
	return unknown
}

// newsToAnswer says whether the model has to go on because of the news. A job that
// the user stopped is no reason: the model reads of it when it goes on anyway. The
// caller holds s.mu.
func (s *Session) newsToAnswer() bool {
	return slices.ContainsFunc(s.news(), func(ended jobs.Ended) bool { return !ended.ByUser })
}

// Watch lets the monitor follow the running turn, whose end closes it.
func (s *Session) Watch(monitor *sessionmonitor.Monitor) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.monitor = monitor
}

// KnownMemories are those that the session was given or looked up already.
func (s *Session) KnownMemories() map[string]bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.known)
}

// Deliver records a note the Session Monitor wrote and offers it to the running
// turn. It says false when no turn is running or the note could not be kept.
func (s *Session) Deliver(note sessionmonitor.Delivery) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.running {
		return false, nil
	}
	if err := s.Record(context.Background(), domain.ActorMonitor, "session_monitor_note", domain.SessionMonitorNotePayload{
		Phase:      string(note.Phase),
		ModelType:  note.ModelType,
		Model:      note.Model,
		Content:    note.Content,
		UnitIDs:    note.UnitIDs,
		DurationMS: note.DurationMS,
	}); err != nil {
		return false, err
	}
	for _, id := range note.UnitIDs {
		s.known[id] = true
	}
	s.supplements = append(s.supplements, agent.Supplement{Origin: model.OriginMemory, Text: notTheUser + note.Content})
	return true, nil
}

// follow keeps what others may see of the turn, and shows the monitor the thinking
// and the tool calls. Of the results of tools it learns only which memories the
// agent has read.
func (s *Session) follow(session *agent.Session, event agent.Event) {
	s.mu.Lock()
	s.seen = *session
	monitor := s.monitor
	if event.Kind == agent.EventToolResult {
		for _, id := range harness.MemoriesIn(event.ToolName, event.Text) {
			s.known[id] = true
		}
	}
	s.mu.Unlock()
	if monitor == nil {
		return
	}
	switch event.Kind {
	case agent.EventThought:
		monitor.Thought(event.Text)
	case agent.EventToolCall:
		monitor.Used(sessionmonitor.ToolUse{Name: event.ToolName, Title: tools.Subject(event.ToolInput), Input: string(event.ToolInput)})
	}
}
