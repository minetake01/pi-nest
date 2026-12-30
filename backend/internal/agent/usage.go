package agent

import (
	"slices"
	"strings"

	"github.com/minetake01/pi-nest/backend/internal/model"
	"github.com/minetake01/pi-nest/backend/internal/prompt"
	"github.com/minetake01/pi-nest/backend/internal/sessionmonitor"
)

// ContextUsage is how full the context of a session is. The groups add up to
// Tokens, and the items of a group to the group.
type ContextUsage struct {
	Tokens int `json:"tokens"`
	// Window is zero when the length the model can take is unknown.
	Window int `json:"window"`
	// Groups are in the order in which the model reads them. A summary is the
	// first message.
	Groups []UsageGroup `json:"groups"`
}

const (
	// UsageSystem is what PiNest itself brings.
	UsageSystem = "system"
	// UsageCustom is what the user set up: instructions, skills, MCP servers.
	UsageCustom = "custom"
	// UsageUser is what the user said and attached, and UsageAgent what the model
	// wrote and its tools returned.
	UsageUser  = "user"
	UsageAgent = "agent"
	// UsageSummary has no items.
	UsageSummary = "summary"
)

type UsageGroup struct {
	Kind   string      `json:"kind"`
	Tokens int         `json:"tokens"`
	Items  []UsageItem `json:"items"`
}

type UsageItem struct {
	Kind string `json:"kind"`
	// Name tells items of one kind apart: a path, an MCP server, a tool.
	Name   string `json:"name,omitempty"`
	Tokens int    `json:"tokens"`
	// Parts are what the item is made of, such as the tools whose results these
	// are, the largest first.
	Parts []UsageItem `json:"parts,omitempty"`
}

// tally adds up items by kind and name, in the order they first came.
type tally []UsageItem

func (t *tally) add(kind, name string, tokens int) {
	if tokens == 0 {
		return
	}
	for index := range *t {
		if item := &(*t)[index]; item.Kind == kind && item.Name == name {
			item.Tokens += tokens
			return
		}
	}
	*t = append(*t, UsageItem{Kind: kind, Name: name, Tokens: tokens})
}

func (t tally) total() int {
	total := 0
	for _, item := range t {
		total += item.Tokens
	}
	return total
}

func (t tally) largestFirst() {
	slices.SortStableFunc(t, func(a, b UsageItem) int { return b.Tokens - a.Tokens })
}

// fit scales the items so that they add up to the total.
func (t tally) fit(total int) {
	sum, seen, given := t.total(), 0, 0
	if sum == 0 {
		return
	}
	for index := range t {
		seen += t[index].Tokens
		upTo := total * seen / sum
		t[index].Tokens = upTo - given
		given = upTo
		tally(t[index].Parts).fit(t[index].Tokens)
	}
}

// Usage measures what the next call would be given, as compaction does. The
// sections are those of the system prompt.
//
// Providers count only the whole. What stands before the conversation is
// estimated, and the messages share the rest by their estimates.
//
// What every session has in the system group comes first; other items are in
// the order of their size.
func (a *Agent) Usage(session *Session, sections []prompt.Section) (ContextUsage, error) {
	request, limits, err := a.request(session)
	if err != nil {
		return ContextUsage{}, err
	}
	usage := ContextUsage{Tokens: session.contextTokens(request)}
	if limits != nil {
		usage.Window = limits.ContextWindow
	}

	var system, custom tally
	for _, section := range sections {
		target := &custom
		if section.Kind == prompt.SectionBase {
			target = &system
		}
		target.add(string(section.Kind), section.Name, textTokens(section.Text))
	}
	for _, tool := range request.Tools {
		tokens := toolTokens([]model.ToolDefinition{tool})
		if tool.Server != "" {
			custom.add("mcp", tool.Server, tokens)
		} else {
			system.add("tools", "", tokens)
		}
	}
	user, agent, added, summary := messageItems(request.Messages)

	custom.largestFirst()
	fixed := slices.Concat(system, custom)
	said := slices.Concat(user, agent, added, tally{{Kind: UsageSummary, Tokens: summary}})
	before := min(fixed.total(), usage.Tokens)
	if said.total() == 0 {
		before = usage.Tokens
	}
	fixed.fit(before)
	said.fit(usage.Tokens - before)

	messages := len(user) + len(agent)
	system = slices.Concat(fixed[:len(system)], said[messages:len(said)-1])
	usage.Groups = []UsageGroup{
		group(UsageSystem, system),
		group(UsageCustom, fixed[len(fixed)-len(custom):]),
		{Kind: UsageSummary, Tokens: said[len(said)-1].Tokens, Items: []UsageItem{}},
		group(UsageUser, said[:len(user)]),
		group(UsageAgent, said[len(user):messages]),
	}
	return usage, nil
}

func group(kind string, items tally) UsageGroup {
	return UsageGroup{Kind: kind, Tokens: items.total(), Items: append([]UsageItem{}, items...)}
}

// messageItems estimates the messages by who made them and what they are. What
// PiNest added and the summary are nobody's words.
func messageItems(messages []model.Message) (user, agent, added tally, summary int) {
	var results, additions tally
	said, attached, answers, thinking, calls, images := 0, 0, 0, 0, 0, 0
	for _, message := range messages {
		origin := originOf(message)
		for _, part := range message.Content {
			if part.Image != nil {
				attached += imageTokens
			}
			if part.Thinking != "" {
				thinking += textTokens(part.Thinking)
			}
			if part.ToolCall != nil {
				calls += textTokens(string(part.ToolCall.Arguments))
			}
			if result := part.ToolResult; result != nil {
				images += imageTokens * len(result.Images)
				results.add("tool", result.Name, textTokens(result.Text))
			}
			if part.Text == "" {
				continue
			}
			tokens := textTokens(part.Text)
			switch {
			case origin == model.OriginSummary:
				summary += tokens
			case origin == model.OriginAdded:
				additions.add(addedKind(part.Text), "", tokens)
			case message.Role == model.RoleAssistant:
				answers += tokens
			default:
				said += tokens
			}
		}
	}
	user.add("said", "", said)
	user.add("attached", "", attached)
	agent.add("answers", "", answers)
	agent.add("thinking", "", thinking)
	agent.add("calls", "", calls)
	if len(results) > 0 {
		results.largestFirst()
		agent = append(agent, UsageItem{Kind: "results", Tokens: results.total(), Parts: results})
	}
	agent.add("result_images", "", images)
	if len(additions) > 0 {
		additions.largestFirst()
		added = tally{{Kind: "added", Tokens: additions.total(), Parts: additions}}
	}
	user.largestFirst()
	agent.largestFirst()
	return user, agent, added, summary
}

const skillBeginning = "The user loaded the skill below with /"

// addedKind tells apart what PiNest adds: a loaded skill, a note of the Session
// Monitor below the line that says who wrote it, and the end of a job.
func addedKind(text string) string {
	if strings.HasPrefix(text, skillBeginning) {
		return "skill"
	}
	if _, note, _ := strings.Cut(text, "\n"); strings.HasPrefix(note, sessionmonitor.Heading) {
		return "memory"
	}
	return "job"
}

// unmarked is how the texts begin that were saved before messages had an origin.
var unmarked = []struct {
	beginning string
	origin    model.Origin
}{
	{"The earlier conversation was replaced by the summary below", model.OriginSummary},
	{"Added automatically by PiNest, not written by the user:", model.OriginAdded},
	{skillBeginning, model.OriginAdded},
}

func originOf(message model.Message) model.Origin {
	if message.Origin != "" || message.Role != model.RoleUser || len(message.Content) == 0 {
		return message.Origin
	}
	for _, known := range unmarked {
		if strings.HasPrefix(message.Content[0].Text, known.beginning) {
			return known.origin
		}
	}
	return ""
}
