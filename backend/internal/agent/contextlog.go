package agent

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/minetake01/pod-harness/backend/internal/model"
	"github.com/minetake01/pod-harness/backend/internal/snapshot"
)

type ContextKind string

const (
	// ContextSystem and ContextTools replace the earlier ones.
	ContextSystem ContextKind = "system"
	ContextTools  ContextKind = "tools"
	// ContextMessage adds one message.
	ContextMessage ContextKind = "message"
	// ContextRewind drops all messages after the first Keep.
	ContextRewind ContextKind = "rewind"
	// ContextCall says that the model was given the context as it is here.
	ContextCall ContextKind = "call"
	// ContextResponse adds the message the model answered the last call with.
	ContextResponse ContextKind = "response"
)

// ContextRecord is one step in the growth of a session's context. What a model
// call was given follows from the records before it, so nothing is stored again
// because the model is called again.
type ContextRecord struct {
	Time     time.Time       `json:"time"`
	Kind     ContextKind     `json:"kind"`
	Digest   snapshot.Digest `json:"digest,omitempty"`
	Keep     int             `json:"keep,omitempty"`
	Call     *CallSettings   `json:"call,omitempty"`
	Response *CallOutcome    `json:"response,omitempty"`
}

type CallSettings struct {
	Model           model.Reference `json:"model"`
	ThinkingLevel   string          `json:"thinking_level,omitempty"`
	MaxOutputTokens int             `json:"max_output_tokens,omitempty"`
	Temperature     *float64        `json:"temperature,omitempty"`
}

type CallOutcome struct {
	Model      model.Reference  `json:"model"`
	Usage      model.Usage      `json:"usage"`
	StopReason model.StopReason `json:"stop_reason"`
}

// recordedContext is the context a log leads to.
type recordedContext struct {
	system, tools snapshot.Digest
	messages      []snapshot.Digest
}

func replayContext(records []ContextRecord) (recordedContext, error) {
	var state recordedContext
	for _, record := range records {
		switch record.Kind {
		case ContextSystem:
			state.system = record.Digest
		case ContextTools:
			state.tools = record.Digest
		case ContextMessage, ContextResponse:
			state.messages = append(state.messages, record.Digest)
		case ContextRewind:
			if record.Keep < 0 || record.Keep > len(state.messages) {
				return state, fmt.Errorf("context log keeps %d of %d messages", record.Keep, len(state.messages))
			}
			state.messages = state.messages[:record.Keep]
		case ContextCall:
		default:
			return state, fmt.Errorf("unknown context record %q", record.Kind)
		}
	}
	return state, nil
}

type contextPart struct {
	data   []byte
	digest snapshot.Digest
}

func encodePart(value any) (contextPart, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return contextPart{}, fmt.Errorf("encode context: %w", err)
	}
	return contextPart{data, snapshot.DigestOf(data)}, nil
}

// recordCall brings the log from the last call's context to this one's. It
// compares contents instead of trusting that a context only grows: a compaction
// and a model that cannot see images change messages that were already recorded.
func (a *Agent) recordCall(session *Session, request model.Request) error {
	log, err := a.options.Sessions.ReadContext(session.SessionID)
	if err != nil {
		return err
	}
	state, err := replayContext(log)
	if err != nil {
		return err
	}
	stored := map[snapshot.Digest]bool{}
	for _, record := range log {
		stored[record.Digest] = true
	}
	now := time.Now().UTC()
	var added []ContextRecord
	add := func(kind ContextKind, part contextPart) error {
		if !stored[part.digest] {
			if _, err := a.options.Snapshots.Put(part.data); err != nil {
				return err
			}
			stored[part.digest] = true
		}
		added = append(added, ContextRecord{Time: now, Kind: kind, Digest: part.digest})
		return nil
	}

	system, err := encodePart(request.System)
	if err != nil {
		return err
	}
	if system.digest != state.system {
		if err := add(ContextSystem, system); err != nil {
			return err
		}
	}
	tools, err := encodePart(request.Tools)
	if err != nil {
		return err
	}
	if tools.digest != state.tools {
		if err := add(ContextTools, tools); err != nil {
			return err
		}
	}
	messages := make([]contextPart, len(request.Messages))
	for index, message := range request.Messages {
		if messages[index], err = encodePart(withStoredImages(message)); err != nil {
			return err
		}
	}
	keep := 0
	for keep < len(messages) && keep < len(state.messages) && messages[keep].digest == state.messages[keep] {
		keep++
	}
	if keep < len(state.messages) {
		added = append(added, ContextRecord{Time: now, Kind: ContextRewind, Keep: keep})
	}
	for _, message := range messages[keep:] {
		if err := add(ContextMessage, message); err != nil {
			return err
		}
	}
	added = append(added, ContextRecord{Time: now, Kind: ContextCall, Call: &CallSettings{
		Model:           request.Model,
		ThinkingLevel:   request.ThinkingLevel,
		MaxOutputTokens: request.MaxOutputTokens,
		Temperature:     request.Temperature,
	}})
	return a.options.Sessions.AppendContext(session.SessionID, added...)
}

func (a *Agent) recordAnswer(session *Session, response *model.Response) error {
	message, err := encodePart(withStoredImages(response.Message))
	if err != nil {
		return err
	}
	if _, err := a.options.Snapshots.Put(message.data); err != nil {
		return err
	}
	return a.options.Sessions.AppendContext(session.SessionID, ContextRecord{
		Time: time.Now().UTC(), Kind: ContextResponse, Digest: message.digest,
		Response: &CallOutcome{Model: response.Model, Usage: response.Usage, StopReason: response.StopReason},
	})
}
