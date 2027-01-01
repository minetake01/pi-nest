package hub

import (
	"context"
	"slices"

	"github.com/minetake01/pod-harness/backend/internal/domain"
	"github.com/minetake01/pod-harness/backend/internal/harness"
	"github.com/minetake01/pod-harness/backend/internal/memory"
	"github.com/minetake01/pod-harness/backend/internal/memoryrunner"
	"github.com/minetake01/pod-harness/backend/internal/serve"
)

// maxMessageText is how many characters of a message name it beside its memories.
const maxMessageText = 200

// sessionMessage is what one message of the user had to do with memory. The
// memories are named by their ids.
type sessionMessage struct {
	EventID string `json:"event_id"`
	Ts      string `json:"ts"`
	Text    string `json:"text"`
	// Done says that the Memory Runner has worked through it.
	Done bool `json:"done"`
	// LeftOut says why it, or a part of it, was not remembered.
	LeftOut []string `json:"left_out"`
	// Learned were written from it.
	Learned []string `json:"learned"`
	// Given were told to the agent by the Session Monitor in the work that
	// followed, and LookedUp were read by the agent itself.
	Given    []string `json:"given"`
	LookedUp []string `json:"looked_up"`
}

type sessionUnit struct {
	ID           string   `json:"id"`
	Scope        string   `json:"scope"`
	Content      string   `json:"content"`
	EditedAt     string   `json:"edited_at,omitempty"`
	SupersededBy *string  `json:"superseded_by"`
	Deleted      bool     `json:"deleted"`
	Replaces     []string `json:"replaces"`
}

type sessionMemory struct {
	// RunnerEnabled says whether what is not done will be.
	RunnerEnabled bool             `json:"runner_enabled"`
	Messages      []sessionMessage `json:"messages"`
	// Units are the memories the messages name, and those that these replaced. One
	// that was erased is missing.
	Units []sessionUnit `json:"units"`
}

// getSessionMemory tells what was remembered from a session and which memories
// were used in it, by the messages of the user.
func (h *Hub) getSessionMemory(c *serve.Call) error {
	result, err := h.sessionMemory(c.Context(), c.PathValue("id"))
	if err != nil {
		return err
	}
	return c.Send(200, result)
}

func (h *Hub) sessionMemory(ctx context.Context, sessionID string) (*sessionMemory, error) {
	result := &sessionMemory{RunnerEnabled: h.Runner.Status().Enabled, Messages: []sessionMessage{}, Units: []sessionUnit{}}
	events, err := h.DB.SessionMemoryEvents(ctx, sessionID, harness.MemoryTools)
	if err != nil {
		return nil, err
	}
	cursor, err := h.DB.Cursor(ctx, memoryrunner.CursorName)
	if err != nil {
		return nil, err
	}
	at := map[string]int{}
	first, last := int64(0), int64(0)
	for _, event := range events {
		if event.Kind == "user_message" {
			if len(result.Messages) == 0 {
				first = event.Seq
			}
			last = event.Seq
			at[event.EventID] = len(result.Messages)
			text := []rune(event.Text())
			result.Messages = append(result.Messages, sessionMessage{
				EventID: event.EventID, Ts: event.Ts, Text: string(text[:min(len(text), maxMessageText)]),
				Done:    cursor != nil && event.Seq <= cursor.Seq,
				LeftOut: []string{}, Learned: []string{}, Given: []string{}, LookedUp: []string{},
			})
			continue
		}
		if len(result.Messages) == 0 {
			continue
		}
		message := &result.Messages[len(result.Messages)-1]
		if event.Kind == "session_monitor_note" {
			ids, _ := event.Payload["unit_ids"].([]any)
			for _, id := range ids {
				if id, ok := id.(string); ok {
					message.Given = withID(message.Given, id)
				}
			}
			continue
		}
		name, _ := event.Payload["name"].(string)
		text, _ := event.Payload["text"].(string)
		for _, id := range harness.MemoriesIn(name, text) {
			message.LookedUp = withID(message.LookedUp, id)
		}
	}
	if len(result.Messages) == 0 {
		return result, nil
	}

	runs, err := h.DB.MemoryRunsOver(ctx, first, last)
	if err != nil {
		return nil, err
	}
	for _, run := range runs {
		for _, left := range run.LeftOut {
			if index, ok := at[left.EventID]; ok {
				result.Messages[index].LeftOut = append(result.Messages[index].LeftOut, left.Reason)
			}
		}
	}

	known, order, err := h.allMemories(ctx)
	if err != nil {
		return nil, err
	}
	for _, id := range order {
		// One written from several messages stands at the last of them.
		index := -1
		for _, source := range known[id].stored.Unit.Sources {
			if found, ok := at[source.EventID]; ok {
				index = max(index, found)
			}
		}
		if index >= 0 {
			result.Messages[index].Learned = append(result.Messages[index].Learned, id)
		}
	}
	named := map[string]bool{}
	for _, message := range result.Messages {
		for _, id := range slices.Concat(message.Learned, message.Given, message.LookedUp) {
			named[id] = true
		}
		for _, id := range message.Learned {
			for _, replaced := range known[id].stored.Unit.Supersedes {
				named[replaced] = true
			}
		}
	}
	for _, id := range order {
		if !named[id] {
			continue
		}
		unit := known[id]
		result.Units = append(result.Units, sessionUnit{
			ID: id, Scope: unit.stored.Unit.Scope, Content: unit.stored.Unit.Content, EditedAt: unit.stored.EditedAt,
			SupersededBy: unit.stored.SupersededBy, Deleted: unit.deleted, Replaces: unit.stored.Unit.Supersedes,
		})
	}
	return result, nil
}

type keptMemory struct {
	stored  memory.StoredUnit
	deleted bool
}

// allMemories reads the memories of every scope, also those out of use, and the
// order they are kept in.
func (h *Hub) allMemories(ctx context.Context) (map[string]keptMemory, []string, error) {
	scopes, err := h.memoryScopes(ctx)
	if err != nil {
		return nil, nil, err
	}
	known, order := map[string]keptMemory{}, []string{}
	keep := func(unit memory.StoredUnit, deleted bool) {
		known[unit.Unit.ID] = keptMemory{unit, deleted}
		order = append(order, unit.Unit.ID)
	}
	for _, scope := range scopes {
		state, err := h.Memory.Scope(ctx, scope)
		if err != nil {
			return nil, nil, err
		}
		for _, unit := range state.Units {
			keep(unit, false)
		}
		for _, tombstone := range state.Tombstones {
			if tombstone.Unit != nil {
				keep(*tombstone.Unit, true)
			}
		}
	}
	slices.SortStableFunc(order, func(a, b string) int {
		left, _ := domain.ParseTime(known[a].stored.CreatedAt)
		right, _ := domain.ParseTime(known[b].stored.CreatedAt)
		return left.Compare(right)
	})
	return known, order, nil
}

func withID(ids []string, id string) []string {
	if slices.Contains(ids, id) {
		return ids
	}
	return append(ids, id)
}
