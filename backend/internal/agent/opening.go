package agent

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/minetake01/pod-harness/backend/internal/model"
	"github.com/minetake01/pod-harness/backend/internal/prompt"
	"github.com/minetake01/pod-harness/backend/internal/snapshot"
	"github.com/minetake01/pod-harness/backend/internal/tools"
)

// NotTheUser opens a text that rides as a user message although the user did
// not say it: the model reads whose words it is looking at.
const NotTheUser = "Added automatically by Pod Harness, not written by the user:\n"

// opening is what a model reads before the conversation. Providers reuse their
// work on a context only up to the first difference, so a session sends the one
// it began with, from a snapshot, and never what the files say now. What changes
// is told at the end of the conversation. Only a compaction, which begins the
// context anew, moves what was told into the opening.
type opening struct {
	Sections []prompt.Section `json:"sections"`
	Tools    []openingTool    `json:"tools"`
}

type openingTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
	Server      string          `json:"server,omitempty"`
}

func (t openingTool) equal(other openingTool) bool {
	return t.Name == other.Name && t.Description == other.Description && string(t.Parameters) == string(other.Parameters)
}

func openingTools(definitions []model.ToolDefinition) []openingTool {
	kept := make([]openingTool, 0, len(definitions))
	for _, tool := range definitions {
		kept = append(kept, openingTool{tool.Name, tool.Description, tool.Parameters, tool.Server})
	}
	return kept
}

func (o opening) definitions() []model.ToolDefinition {
	definitions := make([]model.ToolDefinition, 0, len(o.Tools))
	for _, tool := range o.Tools {
		definitions = append(definitions, model.ToolDefinition{Name: tool.Name, Description: tool.Description, Parameters: tool.Parameters, Server: tool.Server})
	}
	return definitions
}

func (o opening) tool(name string) (openingTool, bool) {
	index := slices.IndexFunc(o.Tools, func(tool openingTool) bool { return tool.Name == name })
	if index < 0 {
		return openingTool{}, false
	}
	return o.Tools[index], true
}

// currentOpening is what a session would begin with now, in the form in which it
// comes back from a snapshot.
func (a *Agent) currentOpening(session *Session) (now opening, err error) {
	if a.options.Instructions != nil {
		now.Sections = a.options.Instructions(session)
	}
	now.Tools = openingTools(a.options.Tools.Definitions())
	part, err := encodePart(now)
	if err != nil {
		return opening{}, err
	}
	now = opening{}
	return now, json.Unmarshal(part.data, &now)
}

// openings returns what the session sends before its messages, and what the
// model knows by now, with the changes it was told.
func (a *Agent) openings(session *Session) (sent, told opening, err error) {
	if session.Opening != "" && a.readPart(session.Opening, &sent) == nil && a.readPart(session.Told, &told) == nil {
		return sent, told, nil
	}
	// A session from before openings were kept goes on with what it sent last.
	log, err := a.options.Sessions.ReadContext(session.SessionID)
	if err != nil {
		return sent, told, err
	}
	state, err := replayContext(log)
	if err != nil {
		return sent, told, err
	}
	now, err := a.currentOpening(session)
	if err != nil || state.system == "" {
		return now, now, err
	}
	var system string
	var definitions []model.ToolDefinition
	if a.readPart(state.system, &system) != nil || a.readPart(state.tools, &definitions) != nil {
		return now, now, nil
	}
	sent = opening{Sections: prompt.Parse(system), Tools: now.Tools}
	// None were sent to a model that cannot call any.
	if len(definitions) > 0 {
		sent.Tools = openingTools(definitions)
		for index, tool := range sent.Tools {
			if same, ok := now.tool(tool.Name); ok {
				sent.Tools[index].Server = same.Server
			}
		}
	}
	return sent, sent, nil
}

func (a *Agent) readPart(digest snapshot.Digest, value any) error {
	data, err := a.options.Snapshots.Get(digest)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, value)
}

func (a *Agent) keepOpenings(session *Session, sent, told opening) error {
	for _, kept := range []struct {
		digest *snapshot.Digest
		value  opening
	}{{&session.Opening, sent}, {&session.Told, told}} {
		part, err := encodePart(kept.value)
		if err != nil {
			return err
		}
		if part.digest == *kept.digest {
			continue
		}
		if _, err := a.options.Snapshots.Put(part.data); err != nil {
			return err
		}
		*kept.digest = part.digest
	}
	return nil
}

// tellChanges adds to the end of the conversation what differs by now from what
// the model knows. It runs at the start of a turn, before the user's words.
func (a *Agent) tellChanges(session *Session) error {
	sent, told, err := a.openings(session)
	if err != nil {
		return err
	}
	now, err := a.currentOpening(session)
	if err != nil {
		return err
	}
	if changes := append(prompt.Changes(told.Sections, now.Sections), toolChanges(sent, told, now)...); len(changes) > 0 {
		text := NotTheUser + "Some of what you were told before has changed. What follows takes its place, and everything that is not mentioned here still holds.\n\n" + strings.Join(changes, "\n\n")
		session.Messages = append(session.Messages, model.Message{
			Role: model.RoleUser, Content: []model.Content{model.TextContent(text)}, Origin: model.OriginChange,
		})
	}
	return a.keepOpenings(session, sent, now)
}

// toolChanges says which tools are others than the model knows. One that the
// session did not begin with cannot be called like the others, because a provider
// takes calls only to the tools it was given.
func toolChanges(sent, told, now opening) []string {
	var direct, relayed []openingTool
	for _, tool := range now.Tools {
		if known, ok := told.tool(tool.Name); ok && known.equal(tool) || tool.Name == tools.RelayName {
			continue
		}
		if _, ok := sent.tool(tool.Name); ok {
			direct = append(direct, tool)
		} else {
			relayed = append(relayed, tool)
		}
	}
	gone := []string{}
	for _, tool := range told.Tools {
		if _, ok := now.tool(tool.Name); !ok {
			gone = append(gone, tool.Name)
		}
	}

	changes := []string{}
	if len(direct) > 0 {
		changes = append(changes, "These tools have a new definition or are available again. Call them directly, by this definition:\n"+described(direct))
	}
	if len(relayed) > 0 {
		if _, ok := sent.tool(tools.RelayName); ok {
			changes = append(changes, fmt.Sprintf("These tools are new or have a new definition. Call them with %s:\n%s", tools.RelayName, described(relayed)))
		} else {
			names := []string{}
			for _, tool := range relayed {
				names = append(names, tool.Name)
			}
			changes = append(changes, "These tools are new, but you cannot call them yet: "+strings.Join(names, ", ")+". They become available when the user compacts this conversation with /compact, or in a new one.")
		}
	}
	if len(gone) > 0 {
		changes = append(changes, "These tools are not available any more: "+strings.Join(gone, ", ")+".")
	}
	return changes
}

func described(list []openingTool) string {
	lines := []string{"<tools>"}
	for _, tool := range list {
		lines = append(lines, fmt.Sprintf("<tool name=%q>\n%s\nParameters: %s\n</tool>", tool.Name, tool.Description, tool.Parameters))
	}
	return strings.Join(append(lines, "</tools>"), "\n")
}
