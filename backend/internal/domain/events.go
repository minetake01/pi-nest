package domain

import (
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/minetake01/pi-nest/backend/internal/digest"
)

const (
	SessionIdle             = "idle"
	SessionActive           = "active"
	SessionAwaitingApproval = "awaiting_approval"
)

var (
	Actors          = []string{ActorUser, ActorAgent, ActorMonitor, ActorGate, ActorSystem}
	SessionStatuses = []string{SessionIdle, SessionActive, SessionAwaitingApproval}
	EventKinds      = []string{
		"user_message", "thought", "assistant_message", "tool_call", "tool_result",
		"permission", "permission_requested", "retry", "session_monitor_note",
		"turn_usage", "side_usage", "compaction", "job_ended",
	}
	toolKinds = []string{"read", "edit", "execute", "search", "fetch", "think", "other"}
)

type EventMeta struct {
	NodeID    string  `json:"node_id"`
	HostOS    string  `json:"host_os"`
	ProjectID *string `json:"project_id"`
	GitHead   *string `json:"git_head"`
}

type Event struct {
	EventID         string    `json:"event_id"`
	SessionID       string    `json:"session_id"`
	ParentSessionID *string   `json:"parent_session_id"`
	Ts              string    `json:"ts"`
	Actor           string    `json:"actor"`
	Kind            string    `json:"kind"`
	Payload         Object    `json:"payload"`
	Meta            EventMeta `json:"meta"`
	// Seq is the Hub's append order; it exists once the event has been read back.
	Seq int64 `json:"seq,omitempty"`
}

// Session is a session with what a person set on it.
type Session struct {
	SessionID string  `json:"session_id"`
	NodeID    string  `json:"node_id"`
	ProjectID *string `json:"project_id"`
	Cwd       *string `json:"cwd"`
	Title     *string `json:"title"`
	CreatedAt string  `json:"created_at"`
	Archived  bool    `json:"archived"`
	// NoMemory keeps what is said in the session out of memory. It is chosen when
	// the session begins and does not change.
	NoMemory bool `json:"no_memory"`
}

type SessionSummary struct {
	SessionID       string  `json:"session_id"`
	ParentSessionID *string `json:"parent_session_id"`
	ProjectID       *string `json:"project_id"`
	NodeID          string  `json:"node_id"`
	Status          string  `json:"status"`
	UpdatedAt       string  `json:"updated_at"`
	Cwd             *string `json:"cwd"`
	Title           *string `json:"title"`
	Archived        bool    `json:"archived"`
	NoMemory        bool    `json:"no_memory"`
}

type Project struct {
	ProjectID string   `json:"project_id"`
	Name      string   `json:"name"`
	Aliases   []string `json:"aliases"`
	CreatedAt string   `json:"created_at"`
}

type Cursor struct {
	Name                 string `json:"name"`
	LastProcessedEventID string `json:"last_processed_event_id"`
	Seq                  int64  `json:"seq"`
	UpdatedAt            string `json:"updated_at"`
}

func ParseEvent(value any) (Event, error) {
	c := &Check{}
	record := c.Object(value, "event")
	kind := c.Enum(Field(record, "kind"), "event.kind", EventKinds)
	event := Event{Kind: kind}
	if c.Err == nil {
		event.Payload = parsePayload(c, kind, Field(record, "payload"))
	}
	event.Ts = c.Time(Field(record, "ts"), "event.ts")
	event.EventID = c.String(Field(record, "event_id"), "event.event_id")
	event.SessionID = c.String(Field(record, "session_id"), "event.session_id")
	event.ParentSessionID = c.Nullable(Field(record, "parent_session_id"), "event.parent_session_id")
	event.Actor = c.Enum(Field(record, "actor"), "event.actor", Actors)
	meta := c.Object(Field(record, "meta"), "event.meta")
	event.Meta = EventMeta{
		NodeID:    c.String(Field(meta, "node_id"), "event.meta.node_id"),
		HostOS:    c.Enum(Field(meta, "host_os"), "event.meta.host_os", HostOSes),
		ProjectID: c.Nullable(Field(meta, "project_id"), "event.meta.project_id"),
		GitHead:   c.Nullable(Field(meta, "git_head"), "event.meta.git_head"),
	}
	return event, c.Err
}

const payloadPath = "event.payload"

// parsePayload keeps only the fields a kind defines, so nothing undocumented
// enters the immutable log.
func parsePayload(c *Check, kind string, value any) Object {
	p := payloadReader{Check: c, in: c.Object(value, payloadPath), out: Object{}}
	switch kind {
	case "user_message":
		p.verbatim("text")
		if attachments := Field(p.in, "attachments"); !IsMissing(attachments) {
			p.out["attachments"] = parseAttachments(c, attachments)
		}
	case "thought":
		p.verbatim("text")
	case "assistant_message":
		p.images()
		p.verbatim("text")
	case "tool_call":
		p.optional("title")
		p.string("tool_call_id")
		p.string("name")
		p.enum("kind", "other", toolKinds)
		if input := Field(p.in, "input"); !IsMissing(input) {
			p.out["input"] = input
		}
	case "tool_result":
		p.optional("name")
		p.images()
		p.string("tool_call_id")
		p.enum("status", "completed", []string{"completed", "failed", "cancelled", "unknown"})
		if outcome := Field(p.in, "outcome"); !IsMissing(outcome) && outcome != nil {
			record := c.Object(outcome, payloadPath+".outcome")
			stored := Object{"kind": c.Enum(Field(record, "kind"), payloadPath+".outcome.kind", []string{"completed", "timed_out", "aborted", "failed", "unknown"})}
			if exit := Field(record, "exit_code"); !IsMissing(exit) && exit != nil {
				stored["exit_code"] = c.Integer(exit, payloadPath+".outcome.exit_code", -1, maxSafeInteger)
			}
			if signal := Field(record, "signal"); !IsMissing(signal) && signal != nil {
				stored["signal"] = c.String(signal, payloadPath+".outcome.signal")
			}
			p.out["outcome"] = stored
		}
		if !IsMissing(Field(p.in, "started_at")) {
			p.time("started_at")
			p.count("duration_ms")
		}
		p.verbatim("text")
	case "permission_requested":
		p.optional("command")
		p.string("request_id")
		p.string("tool_name")
		p.string("title")
		p.verbatim("text")
	case "retry":
		p.count("attempt")
		if !IsMissing(Field(p.in, "delay_ms")) {
			p.count("delay_ms")
		}
		p.verbatim("text")
	case "permission":
		p.optional("command")
		p.optional("reason")
		p.string("request_id")
		p.string("tool_name")
		p.string("title")
		p.enum("decision", "", []string{"allow", "reject", "cancelled"})
		p.enum("decided_by", "", []string{"gate", "user"})
	case "session_monitor_note":
		if IsMissing(Field(p.in, "duration_ms")) {
			c.Fail(payloadPath+".duration_ms", "is required")
		}
		p.count("duration_ms")
		p.enum("phase", "", []string{"initial", "periodic"})
		p.enum("model_type", "", []string{"llm", "decision"})
		p.string("model")
		p.out["content"] = c.Prose(Field(p.in, "content"), payloadPath+".content")
		p.out["unit_ids"] = c.Strings(Field(p.in, "unit_ids"), payloadPath+".unit_ids")
	case "side_usage":
		p.string("model")
		p.enum("purpose", "", SidePurposes)
		p.count("duration_ms")
		p.time("started_at")
		for _, key := range []string{"input_tokens", "output_tokens", "cache_read_tokens"} {
			p.orNull(key, func(value any, path string) any { return c.Count(value, path) })
		}
		p.cost()
		p.optional("account")
	case "turn_usage":
		p.string("model")
		for _, key := range []string{"input_tokens", "output_tokens", "cache_read_tokens", "cache_write_tokens", "reasoning_tokens", "total_tokens", "turn", "duration_ms"} {
			p.count(key)
		}
		p.time("started_at")
		p.orNull("first_token_ms", func(value any, path string) any { return c.Count(value, path) })
		p.cost()
		p.optional("account")
	case "compaction":
		p.verbatim("summary")
	case "job_ended":
		p.string("job_id")
		p.verbatim("command")
		p.enum("status", "", []string{"completed", "failed", "stopped"})
		if exit := Field(p.in, "exit_code"); !IsMissing(exit) {
			p.out["exit_code"] = c.Integer(exit, payloadPath+".exit_code", -1, maxSafeInteger)
		}
		p.verbatim("text")
	}
	return p.out
}

type payloadReader struct {
	*Check
	in, out Object
}

func (p payloadReader) verbatim(key string) {
	p.out[key] = p.Verbatim(Field(p.in, key), payloadPath+"."+key)
}

func (p payloadReader) string(key string) {
	p.out[key] = p.String(Field(p.in, key), payloadPath+"."+key)
}

func (p payloadReader) count(key string) {
	p.out[key] = p.Count(Field(p.in, key), payloadPath+"."+key)
}

func (p payloadReader) time(key string) {
	p.out[key] = p.Time(Field(p.in, key), payloadPath+"."+key)
}

func (p payloadReader) optional(key string) {
	if value := p.Optional(Field(p.in, key), payloadPath+"."+key); value != nil {
		p.out[key] = *value
	}
}

func (p payloadReader) enum(key, fallback string, allowed []string) {
	value := Field(p.in, key)
	if fallback != "" && (value == nil || IsMissing(value)) {
		value = fallback
	}
	p.out[key] = p.Enum(value, payloadPath+"."+key, allowed)
}

func (p payloadReader) orNull(key string, parse func(any, string) any) {
	value := Field(p.in, key)
	if value == nil || IsMissing(value) {
		p.out[key] = nil
		return
	}
	p.out[key] = parse(value, payloadPath+"."+key)
}

func (p payloadReader) cost() {
	p.orNull("cost_usd", func(value any, path string) any {
		if number := p.Number(value, path); number < 0 || math.IsInf(number, 0) {
			p.Fail(path, "expected a finite number >= 0")
		}
		return value
	})
}

func digestOf(c *Check, record Object, path string) string {
	sum := c.String(Field(record, "sha256"), path+".sha256")
	if !digest.Valid(sum) {
		c.Fail(path+".sha256", "expected 64 lowercase hex chars")
	}
	return sum
}

func (p payloadReader) images() {
	value := Field(p.in, "images")
	if IsMissing(value) {
		return
	}
	items := p.Array(value, payloadPath+".images")
	images := make([]any, 0, len(items))
	for index, item := range items {
		path := fmt.Sprintf("%s.images[%d]", payloadPath, index)
		record := p.Object(item, path)
		image := Object{
			"mime_type": p.String(Field(record, "mime_type"), path+".mime_type"),
			"size":      p.Count(Field(record, "size"), path+".size"),
			"sha256":    digestOf(p.Check, record, path),
		}
		if name := Field(record, "name"); !IsMissing(name) {
			image["name"] = p.Verbatim(name, path+".name")
		}
		images = append(images, image)
	}
	p.out["images"] = images
}

func parseAttachments(c *Check, value any) []any {
	items := c.Array(value, payloadPath+".attachments")
	result := make([]any, 0, len(items))
	for index, item := range items {
		path := fmt.Sprintf("%s.attachments[%d]", payloadPath, index)
		record := c.Object(item, path)
		result = append(result, Object{
			"name":      c.String(Field(record, "name"), path+".name"),
			"mime_type": c.String(Field(record, "mime_type"), path+".mime_type"),
			"kind":      c.Enum(Field(record, "kind"), path+".kind", []string{"text", "image"}),
			"size":      c.Count(Field(record, "size"), path+".size"),
			"sha256":    digestOf(c, record, path),
		})
	}
	return result
}

// passages are the texts in an event, as they were written.
func (e Event) passages() []string {
	var keys []string
	switch e.Kind {
	case "user_message", "thought", "assistant_message", "tool_result", "retry", "job_ended":
		keys = []string{"text"}
	case "tool_call":
		keys = []string{"name", "title"}
	case "session_monitor_note":
		keys = []string{"content"}
	case "permission":
		keys = []string{"title", "command", "reason"}
	case "permission_requested":
		keys = []string{"title", "command"}
	case "compaction":
		keys = []string{"summary"}
	}
	found := make([]string, 0, len(keys))
	for _, key := range keys {
		if text, ok := e.Payload[key].(string); ok {
			found = append(found, text)
		}
	}
	return found
}

// Text is the one projection of an event to plain text. Memory citations are
// checked against it, so a quote must appear in it word for word.
func (e Event) Text() string {
	if e.Kind == "tool_call" {
		return strings.Join(e.passages(), " ")
	}
	return strings.Join(e.passages(), "\n")
}

// Find looks for a piece of text in any case, and shows its surroundings in one
// line. In a call it looks also through the whole input, of which the text names
// only the subject.
func (e Event) Find(query string) (excerpt string, ok bool) {
	passages := e.passages()
	if e.Kind == "tool_call" {
		passages = append(passages, stringsIn(e.Payload["input"])...)
	}
	wanted := lower(query)
	for _, passage := range passages {
		folded := lower(passage)
		if at := strings.Index(folded, wanted); at >= 0 {
			// Both have the same number of characters, if not of bytes.
			return excerptAt([]rune(passage), utf8.RuneCountInString(folded[:at]), utf8.RuneCountInString(wanted)), true
		}
	}
	return "", false
}

func lower(text string) string { return strings.Map(unicode.ToLower, text) }

func stringsIn(value any) []string {
	found := []string{}
	switch value := value.(type) {
	case string:
		found = append(found, value)
	case []any:
		for _, item := range value {
			found = append(found, stringsIn(item)...)
		}
	case Object:
		for _, key := range slices.Sorted(maps.Keys(value)) {
			found = append(found, stringsIn(value[key])...)
		}
	}
	return found
}

func excerptAt(text []rune, at, length int) string {
	const before, after = 20, 100
	from, to := max(0, at-before), min(len(text), at+length+after)
	excerpt := strings.Join(strings.Fields(string(text[from:to])), " ")
	if from > 0 {
		excerpt = "…" + excerpt
	}
	if to < len(text) {
		excerpt += "…"
	}
	return excerpt
}
