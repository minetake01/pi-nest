package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/minetake01/pi-nest/backend/internal/domain"
	"github.com/minetake01/pi-nest/backend/internal/protocol"
	"github.com/minetake01/pi-nest/backend/internal/trust"
)

const (
	sidecarStart      = time.Minute
	sessionCreateTime = time.Minute
	// A local model may have to load first, and work without a GPU.
	transcribeTime = 5 * time.Minute
)

// instructions are what a GUI can tell a node, with how long the answer may
// take: zero is the usual limit, and none applies to a turn.
var instructions = map[string]time.Duration{
	"agent.node_models":               0,
	"agent.node_set_defaults":         0,
	"agent.node_settings":             0,
	"agent.node_update_settings":      0,
	"agent.node_set_provider":         0,
	"agent.node_remove_provider":      0,
	"agent.node_set_manual_model":     0,
	"agent.node_remove_manual_model":  0,
	"agent.node_commands":             0,
	"agent.node_list_folders":         0,
	"agent.node_set_project_folder":   0,
	"agent.node_voice":                0,
	"agent.node_voice_save":           0,
	"agent.node_voice_install":        0,
	"agent.node_voice_cancel":         0,
	"agent.node_voice_check_update":   0,
	"agent.node_voice_remove":         0,
	"agent.node_voice_prepare":        0,
	"agent.node_voice_terms":          0,
	"agent.node_voice_transcribe":     transcribeTime,
	"agent.sidecar_status":            0,
	"agent.sidecar_check_update":      0,
	"agent.sidecar_install":           sidecarInstall,
	"agent.sidecar_update":            sidecarInstall,
	"agent.sidecar_start":             sidecarStart,
	"agent.sidecar_credentials":       0,
	"agent.sidecar_quotas":            0,
	"agent.sidecar_delete_credential": 0,
	"agent.sidecar_oauth_start":       0,
	"agent.sidecar_oauth_status":      0,
	"agent.sidecar_oauth_callback":    0,
	"agent.sidecar_oauth_cancel":      0,
	"agent.session_create":            sessionCreateTime,
	"agent.session_prompt":            -1,
	"agent.session_steer":             0,
	"agent.session_cancel":            0,
	"agent.session_set_config":        0,
	"agent.session_get_config":        0,
	"agent.session_context":           0,
	"agent.permission_respond":        0,
}

// instruct has the node carry out what a GUI signed. The turn of a prompt goes
// on after the GUI that asked left.
func (r *relay) instruct(c *client, raw json.RawMessage) (any, error) {
	var params struct {
		Instruction trust.Signed `json:"instruction"`
	}
	if err := json.Unmarshal(raw, &params); err != nil {
		return nil, domain.Invalid("params", err.Error())
	}
	instruction, err := trust.PeekInstruction(params.Instruction)
	if err != nil {
		return nil, domain.Invalid("params.instruction", err.Error())
	}
	if params.Instruction.Signer != c.who.key {
		return nil, domain.Forbidden("The instruction is signed by another device")
	}
	timeout, known := instructions[instruction.Method]
	if !known {
		return nil, &domain.Error{RPC: domain.RPCMethodNotFound, Message: "Unknown method: " + instruction.Method}
	}
	aboutSession := strings.HasPrefix(instruction.Method, "agent.session_") && instruction.Method != "agent.session_create"
	if !aboutSession && instruction.Method != "agent.permission_respond" {
		return r.carryOut(params.Instruction, instruction.Method, timeout)
	}

	var about struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal(instruction.Params, &about); err != nil || about.SessionID == "" {
		return nil, domain.Invalid("params.instruction", "it names no session")
	}
	if err := r.hub.ensure(r.life, about.SessionID); err != nil {
		return nil, err
	}
	if instruction.Method == "agent.session_prompt" {
		if err := r.hub.turns.begin(about.SessionID, c.id); err != nil {
			return nil, err
		}
		defer func() {
			r.hub.turns.end(about.SessionID)
			r.sessionsChanged()
		}()
		// Whoever continues a session wants it back among the others.
		if err := r.hub.DB.SetSessionArchived(r.life, about.SessionID, false); err != nil {
			return nil, err
		}
		r.sessionsChanged()
	}
	return r.carryOut(params.Instruction, instruction.Method, timeout)
}

// carryOut waits without a limit when timeout is negative: a turn takes as long
// as it takes.
func (r *relay) carryOut(instruction trust.Signed, method string, timeout time.Duration) (any, error) {
	if timeout == 0 {
		timeout = r.hub.Node.Timeout
	}
	type outcome struct {
		answer trust.Signed
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		answer, err := r.hub.Node.Handle(context.Background(), instruction)
		done <- outcome{answer, err}
	}()
	var expired <-chan time.Time
	if timeout > 0 {
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		expired = timer.C
	}
	select {
	case outcome := <-done:
		if outcome.err != nil {
			return nil, &protocol.RPCError{Code: domain.RPCHubError, Message: outcome.err.Error()}
		}
		return outcome.answer, nil
	case <-expired:
		return nil, &domain.Error{RPC: domain.RPCHubError, Message: fmt.Sprintf("Node %s timed out handling %s", r.hub.Node.Name, method)}
	}
}
