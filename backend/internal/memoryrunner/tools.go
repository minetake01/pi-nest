package memoryrunner

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/minetake01/pod-harness/backend/internal/domain"
	"github.com/minetake01/pod-harness/backend/internal/memory"
	"github.com/minetake01/pod-harness/backend/internal/model"
	"github.com/minetake01/pod-harness/backend/internal/recorddb"
	"github.com/minetake01/pod-harness/backend/internal/tools"
)

const (
	// related is how many existing memories a draft is compared with.
	related = 5
	// everyProject stands where a project id could, so that a memory never
	// becomes global because the model forgot to say what it is about.
	everyProject = "global"
)

// desk holds what one run has written and what it still has to deal with.
// Nothing is saved before it was compared with the existing memories.
type desk struct {
	store    *memory.Store
	db       *recorddb.DB
	runID    string
	projects []domain.Project
	// messages are the ids of the run's messages, in order; done says which are
	// dealt with.
	messages []string
	done     map[string]bool
	// images are those the model was shown, by their message.
	images  map[string][]model.Image
	drafts  []*draft
	written int
	leftOut []domain.LeftOut
}

type draft struct {
	memory.Draft
	id       string
	scope    string
	content  string
	reviewed bool
}

func newDesk(store *memory.Store, db *recorddb.DB, runID string, projects []domain.Project, events []domain.Event, images map[string][]model.Image) *desk {
	d := &desk{store: store, db: db, runID: runID, projects: projects, done: map[string]bool{}, images: images}
	for _, event := range events {
		d.messages = append(d.messages, event.EventID)
	}
	return d
}

// undone says what is left to do, and nothing when the run is complete.
func (d *desk) undone() string {
	parts := []string{}
	if len(d.drafts) > 0 {
		ids := []string{}
		for _, draft := range d.drafts {
			ids = append(ids, draft.id)
		}
		parts = append(parts, "Drafts neither saved nor dropped: "+strings.Join(ids, ", ")+".")
	}
	if waiting := d.waiting(); len(waiting) > 0 {
		parts = append(parts, "Messages neither drafted from nor skipped: "+strings.Join(waiting, ", ")+".")
	}
	return strings.Join(parts, " ")
}

// waiting are the messages that nothing was done with yet.
func (d *desk) waiting() []string {
	return slices.DeleteFunc(slices.Clone(d.messages), func(id string) bool { return d.done[id] || d.drafted(id) })
}

func (d *desk) drafted(eventID string) bool {
	return slices.ContainsFunc(d.drafts, func(draft *draft) bool {
		return slices.ContainsFunc(draft.Sources(), func(source domain.Evidence) bool { return source.EventID == eventID })
	})
}

func (d *desk) find(id string) (*draft, error) {
	for _, draft := range d.drafts {
		if draft.id == id {
			return draft, nil
		}
	}
	return nil, fmt.Errorf("there is no open draft %q", id)
}

// finish takes a draft off the desk; its messages are dealt with.
func (d *desk) finish(finished *draft) {
	d.drafts = slices.DeleteFunc(d.drafts, func(draft *draft) bool { return draft == finished })
	for _, source := range finished.Sources() {
		d.done[source.EventID] = true
	}
}

type draftArgs struct {
	DraftID   string            `json:"draft_id"`
	ProjectID string            `json:"project_id"`
	Content   string            `json:"content"`
	Sources   []domain.Evidence `json:"sources"`
}

func (d *desk) draft(ctx context.Context, args draftArgs) (any, error) {
	scope := domain.GlobalScope
	if args.ProjectID != everyProject {
		if !slices.ContainsFunc(d.projects, func(project domain.Project) bool { return project.ProjectID == args.ProjectID }) {
			return nil, fmt.Errorf("there is no project %q; use a project_id from the list of projects, or global", args.ProjectID)
		}
		scope = domain.ProjectScope(args.ProjectID)
	}
	if strings.Contains(strings.TrimSpace(args.Content), "\n") {
		return nil, fmt.Errorf("content has several lines; a memory is about one matter, so write a draft for each")
	}
	checked, err := d.store.Draft(ctx, scope, args.Content, args.Sources)
	if err != nil {
		return nil, err
	}
	next := draft{Draft: checked, scope: scope, content: strings.TrimSpace(args.Content)}
	if args.DraftID != "" {
		existing, err := d.find(args.DraftID)
		if err != nil {
			return nil, err
		}
		next.id = existing.id
		*existing = next
	} else {
		d.written++
		next.id = fmt.Sprintf("d%d", d.written)
		d.drafts = append(d.drafts, &next)
	}
	return map[string]any{"draft_id": next.id}, nil
}

type readArgs struct {
	EventID string `json:"event_id"`
	Before  *int   `json:"before"`
	Answer  bool   `json:"answer"`
}

type spoken struct {
	EventID string `json:"event_id"`
	Kind    string `json:"kind"`
	Ts      string `json:"ts"`
	Text    string `json:"text"`
}

// read shows what was said and nothing else. The other events of a session are
// long, and among them are memories that an agent looked up.
func (d *desk) read(ctx context.Context, args readArgs) (any, error) {
	target, err := d.db.Event(ctx, args.EventID)
	if err != nil {
		return nil, err
	}
	if target == nil {
		return nil, fmt.Errorf("there is no event %q", args.EventID)
	}
	before := 2
	if args.Before != nil {
		before = *args.Before
	}
	events := []domain.Event{}
	if before > 0 {
		if events, err = d.db.ReadEvents(ctx, recorddb.EventQuery{
			SessionID: &target.SessionID, BeforeSeq: &target.Seq, Kinds: []string{"user_message", "assistant_message"}, Limit: min(before, 20),
		}); err != nil {
			return nil, err
		}
	}
	messages := []spoken{}
	for _, event := range append(events, *target) {
		messages = append(messages, spoken{event.EventID, event.Kind, event.Ts, said(event, d.images[event.EventID] != nil)})
	}
	if args.Answer {
		answer, err := d.answer(ctx, target)
		if err != nil {
			return nil, err
		}
		if answer != nil {
			messages = append(messages, spoken{answer.EventID, answer.Kind, answer.Ts, answer.Text()})
		}
	}
	return map[string]any{"messages": messages}, nil
}

// answer is the last thing the agent said before the user spoke again, or nil
// when it said nothing.
func (d *desk) answer(ctx context.Context, message *domain.Event) (*domain.Event, error) {
	later, err := d.db.ReadEvents(ctx, recorddb.EventQuery{
		SessionID: &message.SessionID, AfterSeq: &message.Seq, Kinds: []string{"user_message", "assistant_message"}, Limit: 200,
	})
	if err != nil {
		return nil, err
	}
	if next := slices.IndexFunc(later, func(event domain.Event) bool { return event.Kind == "user_message" }); next >= 0 {
		later = later[:next]
	}
	if len(later) == 0 {
		return nil, nil
	}
	return &later[len(later)-1], nil
}

type existingMemory struct {
	ID           string `json:"id"`
	Content      string `json:"content"`
	StatedAt     string `json:"stated_at"`
	EditedByUser bool   `json:"edited_by_user,omitempty"`
}

type deletedMemory struct {
	ID        string `json:"id"`
	Content   string `json:"content"`
	DeletedAt string `json:"deleted_at"`
}

type reviewedDraft struct {
	DraftID  string           `json:"draft_id"`
	Content  string           `json:"content"`
	Existing []existingMemory `json:"existing"`
	Deleted  []deletedMemory  `json:"deleted_by_user,omitempty"`
}

func (d *desk) review(ctx context.Context, _ struct{}) (any, error) {
	if waiting := d.waiting(); len(waiting) > 0 {
		return nil, fmt.Errorf("first draft from or skip these messages: %s", strings.Join(waiting, ", "))
	}
	reviewed := []reviewedDraft{}
	for _, draft := range d.drafts {
		active, deleted, err := d.store.Related(ctx, draft.Draft, related)
		if err != nil {
			return nil, err
		}
		view := reviewedDraft{DraftID: draft.id, Content: draft.content, Existing: []existingMemory{}}
		for _, unit := range active {
			view.Existing = append(view.Existing, existingMemory{unit.Unit.ID, unit.Unit.Content, unit.Stated(), unit.EditedAt != ""})
		}
		for _, tombstone := range deleted {
			view.Deleted = append(view.Deleted, deletedMemory{tombstone.ID, tombstone.Unit.Unit.Content, tombstone.RetiredAt})
		}
		draft.reviewed = true
		reviewed = append(reviewed, view)
	}
	return map[string]any{"drafts": reviewed}, nil
}

type saveArgs struct {
	DraftID  string   `json:"draft_id"`
	Replaces []string `json:"replaces"`
}

func (d *desk) save(ctx context.Context, args saveArgs) (any, error) {
	draft, err := d.find(args.DraftID)
	if err != nil {
		return nil, err
	}
	if !draft.reviewed {
		return nil, fmt.Errorf("draft %s was not compared with the existing memories yet; call memory_review first", draft.id)
	}
	id, err := d.store.Save(ctx, draft.Draft, args.Replaces, d.runID)
	if err != nil {
		return nil, err
	}
	d.finish(draft)
	return map[string]any{"memory_id": id}, nil
}

type dropArgs struct {
	DraftID string `json:"draft_id"`
	Reason  string `json:"reason"`
}

func (d *desk) drop(_ context.Context, args dropArgs) (any, error) {
	draft, err := d.find(args.DraftID)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(args.Reason) == "" {
		return nil, fmt.Errorf("reason must not be blank")
	}
	seen := map[string]bool{}
	for _, source := range draft.Sources() {
		if slices.Contains(d.messages, source.EventID) && !seen[source.EventID] {
			seen[source.EventID] = true
			d.leftOut = append(d.leftOut, domain.LeftOut{EventID: source.EventID, Reason: args.Reason})
		}
	}
	d.finish(draft)
	return map[string]any{"dropped": draft.id}, nil
}

type skipArgs struct {
	EventID string `json:"event_id"`
	Reason  string `json:"reason"`
}

func (d *desk) skip(_ context.Context, args skipArgs) (any, error) {
	if !slices.Contains(d.messages, args.EventID) {
		return nil, fmt.Errorf("%q is not one of the messages to work through", args.EventID)
	}
	if strings.TrimSpace(args.Reason) == "" {
		return nil, fmt.Errorf("reason must not be blank")
	}
	d.done[args.EventID] = true
	d.leftOut = append(d.leftOut, domain.LeftOut{EventID: args.EventID, Reason: args.Reason})
	return map[string]any{"skipped": args.EventID}, nil
}

func (d *desk) tools() []tools.Tool {
	return []tools.Tool{
		tool("conversation_read", "Read what the user and the agent said in a session up to a message, oldest first and complete. The agent's tool calls are not included.",
			`{"type":"object","properties":{"event_id":{"type":"string","description":"The message to read up to."},"before":{"type":"integer","minimum":1,"maximum":20,"description":"How many messages before it to include. Defaults to 2."},"answer":{"type":"boolean","description":"Whether to include the last thing the agent said in answer to it."}},"required":["event_id"]}`, d.read),
		tool("memory_draft", "Write one memory as a draft. Nothing is saved yet.",
			`{"type":"object","properties":{
				"content":{"type":"string","description":"The memory, in the user's language: one matter, without line breaks or lists."},
				"project_id":{"type":"string","description":"The project the memory is about, which can differ from the one the message was sent in; global for what is not about any one of them."},
				"sources":{"type":"array","minItems":1,"description":"What the memory was written from: at least one user_message, and the assistant_message its words refer to, if any.","items":{"type":"object","properties":{"event_id":{"type":"string"},"quote":{"type":"string","description":"Text copied word for word from the event."}},"required":["event_id","quote"]}},
				"draft_id":{"type":"string","description":"Only to rewrite an open draft: its id. It has to be reviewed again."}
			},"required":["content","project_id","sources"]}`, d.draft),
		tool("message_skip", "Note that a message holds nothing to remember. For a message you drafted from, call it only when the user could miss something you left out.",
			`{"type":"object","properties":{"event_id":{"type":"string"},"reason":{"type":"string","description":"What is left out and why, in one short sentence for the user, in the user's language. The user does not see draft ids."}},"required":["event_id","reason"]}`, d.skip),
		tool("memory_review", "Compare all open drafts with memory. Shows for each the closest existing memories and those the user deleted. Call it when every message is drafted from or skipped.",
			`{"type":"object","properties":{}}`, d.review),
		tool("memory_save", "Save a reviewed draft. Name in replaces only the existing memories that no longer hold or that the draft fully covers. One that holds something the draft lacks stays, unless you first rewrite the draft to keep it.",
			`{"type":"object","properties":{"draft_id":{"type":"string"},"replaces":{"type":"array","items":{"type":"string"},"description":"Ids of the existing memories the draft takes the place of; leave it out when there are none."}},"required":["draft_id"]}`, d.save),
		tool("memory_drop", "Discard a draft: an existing memory already says all of it, or the user deleted such a memory and has not said it again since.",
			`{"type":"object","properties":{"draft_id":{"type":"string"},"reason":{"type":"string","description":"Why, in one short sentence for the user, in the user's language."}},"required":["draft_id","reason"]}`, d.drop),
	}
}

type deskTool[T any] struct {
	definition model.ToolDefinition
	run        func(context.Context, T) (any, error)
}

func tool[T any](name, description, parameters string, run func(context.Context, T) (any, error)) tools.Tool {
	return &deskTool[T]{model.ToolDefinition{Name: name, Description: description, Parameters: json.RawMessage(parameters)}, run}
}

func (t *deskTool[T]) Name() string { return t.definition.Name }

func (t *deskTool[T]) Definition() model.ToolDefinition { return t.definition }

func (t *deskTool[T]) Execute(ctx context.Context, raw json.RawMessage, _ *tools.Environment) (tools.Result, error) {
	var args T
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &args); err != nil {
			return tools.Result{Text: fmt.Sprintf("Invalid %s arguments: %v", t.Name(), err), IsError: true}, nil
		}
	}
	result, err := t.run(ctx, args)
	if err != nil {
		return tools.Result{Text: fmt.Sprintf("%s failed: %v", t.Name(), err), IsError: true}, nil
	}
	data, err := domain.Marshal(result)
	return tools.Result{Text: string(data)}, err
}
