package hubclient

import "encoding/json"

const (
	ActorUser    = "user"
	ActorAgent   = "agent"
	ActorMonitor = "monitor"
	ActorGate    = "gate"
	ActorSystem  = "system"
)

type EventMeta struct {
	NodeID    string  `json:"node_id"`
	HostOS    string  `json:"host_os"`
	ProjectID *string `json:"project_id"`
	GitHead   *string `json:"git_head"`
}

type CanonicalEvent struct {
	EventID         string    `json:"event_id"`
	SessionID       string    `json:"session_id"`
	ParentSessionID *string   `json:"parent_session_id"`
	Ts              string    `json:"ts"`
	Actor           string    `json:"actor"`
	Kind            string    `json:"kind"`
	Payload         any       `json:"payload"`
	Meta            EventMeta `json:"meta"`
}

type BlobDigest struct {
	Key         string `json:"key"`
	SHA256      string `json:"sha256"`
	Size        int    `json:"size"`
	ContentType string `json:"content_type,omitempty"`
}

type UserMessagePayload struct {
	Text        string             `json:"text"`
	Attachments []PromptAttachment `json:"attachments,omitempty"`
}

// PromptAttachment says what was attached; the bytes are in the snapshot store.
type PromptAttachment struct {
	Name     string `json:"name"`
	MIMEType string `json:"mime_type"`
	Kind     string `json:"kind"`
	Size     int    `json:"size"`
	SHA256   string `json:"sha256"`
}

// Image is a picture a tool returned or an answer shows; the bytes are in the
// snapshot store. In an answer, Name is the address its Markdown gives.
type Image struct {
	Name     string `json:"name,omitempty"`
	MIMEType string `json:"mime_type"`
	Size     int    `json:"size"`
	SHA256   string `json:"sha256"`
}

type ThoughtPayload struct {
	Text string `json:"text"`
}

type AssistantMessagePayload struct {
	Text   string      `json:"text"`
	Images []Image     `json:"images,omitempty"`
	Blob   *BlobDigest `json:"blob,omitempty"`
}

type ToolCallPayload struct {
	ToolCallID string          `json:"tool_call_id"`
	Name       string          `json:"name"`
	Kind       string          `json:"kind"`
	Title      string          `json:"title,omitempty"`
	Input      json.RawMessage `json:"input,omitempty"`
	Blob       *BlobDigest     `json:"blob,omitempty"`
}

type ToolResultPayload struct {
	ToolCallID string      `json:"tool_call_id"`
	Name       string      `json:"name,omitempty"`
	Status     string      `json:"status"`
	Text       string      `json:"text"`
	Images     []Image     `json:"images,omitempty"`
	Blob       *BlobDigest `json:"blob,omitempty"`
	// Outcome says how the call came to its end: how it finished, its exit
	// code, the signal that ended it.
	Outcome *OutcomePayload `json:"outcome,omitempty"`
	// StartedAt and DurationMS are absent for a call that never ran.
	StartedAt  string `json:"started_at,omitempty"`
	DurationMS *int64 `json:"duration_ms,omitempty"`
}

type OutcomePayload struct {
	Kind     string `json:"kind"`
	ExitCode *int   `json:"exit_code,omitempty"`
	Signal   string `json:"signal,omitempty"`
}

type PermissionPayload struct {
	RequestID string `json:"request_id"`
	ToolName  string `json:"tool_name"`
	Title     string `json:"title"`
	Command   string `json:"command,omitempty"`
	Decision  string `json:"decision"`
	DecidedBy string `json:"decided_by"`
	Reason    string `json:"reason,omitempty"`
}

// PermissionRequestedPayload records that a call was held for a decision. The
// text is the line the transcript shows while the ask is open.
type PermissionRequestedPayload struct {
	Text      string `json:"text"`
	RequestID string `json:"request_id"`
	ToolName  string `json:"tool_name"`
	Title     string `json:"title"`
	Command   string `json:"command,omitempty"`
}

// RetryPayload records one automatic retry of a model call, or the recovery
// from a context the model refused. The text explains what failed and what
// happens next.
type RetryPayload struct {
	Text    string `json:"text"`
	Attempt int    `json:"attempt"`
	DelayMS int64  `json:"delay_ms,omitempty"`
}

// TurnUsagePayload is about one model call of a turn. The input tokens include
// the cached ones. CostUSD is null when the price is unknown or nothing is
// charged per token, FirstTokenMS when the call had no output.
type TurnUsagePayload struct {
	Model            string   `json:"model"`
	InputTokens      int      `json:"input_tokens"`
	OutputTokens     int      `json:"output_tokens"`
	CacheReadTokens  int      `json:"cache_read_tokens"`
	CacheWriteTokens int      `json:"cache_write_tokens"`
	ReasoningTokens  int      `json:"reasoning_tokens"`
	TotalTokens      int      `json:"total_tokens"`
	CostUSD          *float64 `json:"cost_usd"`
	Turn             int      `json:"turn"`
	StartedAt        string   `json:"started_at"`
	DurationMS       int64    `json:"duration_ms"`
	FirstTokenMS     *int64   `json:"first_token_ms"`
	// Account is the subscription login that answered, as its sidecar names it.
	Account string `json:"account,omitempty"`
}

type SessionMetaPayload struct {
	Cwd       string  `json:"cwd"`
	Model     *string `json:"model,omitempty"`
	GitBranch *string `json:"git_branch,omitempty"`
}

type CompactionPayload struct {
	Summary string `json:"summary"`
}

// JobEndedPayload records the end of a background job that its session was told
// of. The text is what the model reads.
type JobEndedPayload struct {
	JobID    string `json:"job_id"`
	Command  string `json:"command"`
	Status   string `json:"status"`
	ExitCode *int   `json:"exit_code,omitempty"`
	Text     string `json:"text"`
}

// SessionMonitorNotePayload records a supplement the Session Monitor offered
// to a running turn. The text is already verified against the memory source;
// the event keeps the evidence so the transcript shows what was injected.
type SessionMonitorNotePayload struct {
	Phase      string   `json:"phase"`
	ModelType  string   `json:"model_type"`
	Model      string   `json:"model"`
	Content    string   `json:"content"`
	UnitIDs    []string `json:"unit_ids"`
	DurationMS int64    `json:"duration_ms"`
	Confidence *float64 `json:"confidence,omitempty"`
}

func ToolKindForName(name string) string {
	switch name {
	case "read":
		return "read"
	case "write", "edit":
		return "edit"
	case "bash", "pwsh", "zsh":
		return "execute"
	default:
		return "other"
	}
}
