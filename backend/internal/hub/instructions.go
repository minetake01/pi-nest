package hub

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/minetake01/pi-nest/backend/internal/domain"
	"github.com/minetake01/pi-nest/backend/internal/trust"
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

// instruct carries a signed instruction to its node and the node's signed
// answer back. The Hub reads both to keep its records, and can change neither.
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
	member, ok := r.hub.Devices.Registry().Active(instruction.To)
	if !ok || member.Role != trust.RoleNode {
		return nil, domain.Invalid("params.instruction", "it is for a node that is not registered")
	}
	node := member.Name
	send := func() (trust.Answer, any, error) {
		raw, err := r.callNode(node, "agent.instruct", params, timeout)
		if err != nil {
			return trust.Answer{}, nil, err
		}
		var signed trust.Signed
		if err := json.Unmarshal(raw, &signed); err != nil {
			return trust.Answer{}, nil, err
		}
		answer, err := trust.PeekAnswer(signed)
		return answer, signed, err
	}

	if instruction.Method == "agent.session_create" {
		answer, signed, err := send()
		if err == nil && answer.Error == nil {
			err = r.sessionCreated(node, answer.Result)
		}
		return signed, err
	}
	if !strings.HasPrefix(instruction.Method, "agent.session_") && instruction.Method != "agent.permission_respond" {
		_, signed, err := send()
		return signed, err
	}

	var about struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal(instruction.Params, &about); err != nil || about.SessionID == "" {
		return nil, domain.Invalid("params.instruction", "it names no session")
	}
	owner, err := r.owner(about.SessionID)
	if err != nil {
		return nil, err
	}
	if owner != node {
		return nil, domain.SessionBindingConflict(about.SessionID, owner, node)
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
	_, signed, err := send()
	return signed, err
}

func (r *relay) sessionCreated(node string, result json.RawMessage) error {
	var created struct {
		SessionID string  `json:"session_id"`
		ProjectID *string `json:"project_id"`
		Cwd       string  `json:"cwd"`
	}
	if err := json.Unmarshal(result, &created); err != nil || created.SessionID == "" {
		return domain.Invalid("session", "node "+node+" returned an invalid session")
	}
	session, err := r.hub.DB.EnsureSession(r.life, domain.Session{
		SessionID: created.SessionID, NodeID: node, ProjectID: created.ProjectID, Cwd: &created.Cwd, CreatedAt: domain.Now(),
	})
	if err != nil {
		return err
	}
	if session.NodeID != node {
		return domain.SessionBindingConflict(created.SessionID, session.NodeID, node)
	}
	r.sessionsChanged()
	return nil
}
