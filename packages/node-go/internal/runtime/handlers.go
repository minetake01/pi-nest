package runtime

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/minetake01/pi-nest/node-go/internal/agent"
	"github.com/minetake01/pi-nest/node-go/internal/hub"
	"github.com/minetake01/pi-nest/node-go/internal/model"
	"github.com/minetake01/pi-nest/node-go/internal/skills"
)

func (r *Runtime) handleRequest(ctx context.Context, method string, raw json.RawMessage) (any, error) {
	switch method {
	case "agent.node_models":
		return r.nodeModels()
	case "agent.node_set_defaults":
		return r.handleSetDefaults(raw)
	case "agent.session_create":
		return r.handleSessionCreate(ctx, raw)
	case "agent.session_prompt":
		return r.handleSessionPrompt(ctx, raw)
	case "agent.session_steer":
		return r.handleSessionSteer(raw)
	case "agent.session_cancel":
		return r.handleSessionCancel(raw)
	case "agent.session_set_config":
		return r.handleSessionSetConfig(raw)
	case "agent.permission_respond":
		return r.handlePermissionRespond(raw)
	case "agent.sidecar_status":
		return r.sidecarStatus(ctx)
	case "agent.sidecar_install":
		return r.sidecarInstall(ctx)
	case "agent.sidecar_update":
		return r.sidecarUpdate(ctx)
	case "agent.sidecar_oauth_start":
		var params struct {
			Provider string `json:"provider"`
		}
		if err := decodeParams(raw, &params); err != nil {
			return nil, err
		}
		return r.sidecarOAuthStart(ctx, params.Provider)
	case "agent.sidecar_oauth_status":
		var params struct {
			State string `json:"state"`
		}
		if err := decodeParams(raw, &params); err != nil {
			return nil, err
		}
		return r.sidecarOAuthStatus(ctx, params.State)
	case "agent.sidecar_oauth_callback":
		var params struct {
			RedirectURL string `json:"redirect_url"`
		}
		if err := decodeParams(raw, &params); err != nil {
			return nil, err
		}
		return r.sidecarOAuthCallback(ctx, params.RedirectURL)
	case "agent.sidecar_oauth_cancel":
		var params struct {
			State string `json:"state"`
		}
		if err := decodeParams(raw, &params); err != nil {
			return nil, err
		}
		if err := r.sidecarOAuthCancel(ctx, params.State); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil
	default:
		return nil, fmt.Errorf("Unknown node RPC method: %s", method)
	}
}

func (r *Runtime) handleSetDefaults(raw json.RawMessage) (any, error) {
	var params struct {
		Model         string  `json:"model"`
		ThinkingLevel *string `json:"thinking_level"`
	}
	if err := json.Unmarshal(raw, &params); err != nil {
		return nil, fmt.Errorf("invalid set defaults params: %w", err)
	}
	level := ""
	if params.ThinkingLevel != nil {
		level = *params.ThinkingLevel
	}
	if err := r.setNodeConfig(params.Model, level); err != nil {
		return nil, err
	}
	reference, _ := model.ParseReference(params.Model)
	return map[string]any{
		"provider":       string(reference.Backend) + ":" + reference.Provider,
		"model":          reference.Model,
		"thinking_level": r.nodeCfg.ThinkingLevel,
	}, nil
}

func (r *Runtime) handleSessionCreate(ctx context.Context, raw json.RawMessage) (any, error) {
	var params struct {
		Cwd       string `json:"cwd"`
		ProjectID string `json:"project_id"`
		Model     string `json:"model"`
	}
	if err := json.Unmarshal(raw, &params); err != nil {
		return nil, fmt.Errorf("invalid session create params: %w", err)
	}
	sessionID, err := hub.NewUUIDv7()
	if err != nil {
		return nil, err
	}
	cwd := params.Cwd
	if cwd == "" {
		cwd = filepath.Join(r.config.StateDir, "workspaces", sessionID)
		if err := os.MkdirAll(cwd, 0o700); err != nil {
			return nil, fmt.Errorf("create scratch workspace: %w", err)
		}
	}
	var projectID *string
	if params.ProjectID != "" {
		id := params.ProjectID
		projectID = &id
	} else if params.Cwd != "" {
		resolved, _, err := r.projects.Resolve(ctx, cwd)
		if err != nil {
			return nil, err
		}
		projectID = resolved
	}
	modelString := params.Model
	if modelString == "" {
		modelString = r.nodeCfg.DefaultModel
	}
	if modelString == "" {
		return nil, fmt.Errorf("No default model is configured for this node")
	}
	reference, err := model.ParseReference(modelString)
	if err != nil {
		return nil, err
	}
	session := agent.NewSession(sessionID, r.config.NodeID, cwd, projectID, reference)
	session.ThinkingLevel = r.nodeCfg.ThinkingLevel
	if err := r.sessions.Save(session); err != nil {
		return nil, err
	}
	if _, err := r.liveSession(sessionID); err != nil {
		return nil, err
	}
	return map[string]any{
		"session_id":         sessionID,
		"project_id":         projectID,
		"cwd":                cwd,
		"config_options":     r.configOptions(session),
		"available_commands": r.commands(session),
	}, nil
}

type promptBlock struct {
	Type     string `json:"type"`
	Text     string `json:"text"`
	Data     string `json:"data"`
	MIMEType string `json:"mime_type"`
}

func (r *Runtime) handleSessionPrompt(ctx context.Context, raw json.RawMessage) (any, error) {
	var params struct {
		SessionID string        `json:"session_id"`
		Blocks    []promptBlock `json:"blocks"`
	}
	if err := json.Unmarshal(raw, &params); err != nil {
		return nil, fmt.Errorf("invalid session prompt params: %w", err)
	}
	live, err := r.liveSession(params.SessionID)
	if err != nil {
		return nil, err
	}
	live.mu.Lock()
	if live.running {
		live.mu.Unlock()
		return nil, fmt.Errorf("Session %s already has a running turn", params.SessionID)
	}
	live.running = true
	runCtx, cancel := context.WithCancel(context.Background())
	live.cancel = cancel
	live.mu.Unlock()
	defer func() {
		cancel()
		if live.monitor != nil {
			live.monitor.EndTurn()
		}
		live.mu.Lock()
		live.running = false
		live.cancel = nil
		live.mu.Unlock()
	}()

	texts := make([]string, 0)
	content := make([]model.Content, 0)
	for _, block := range params.Blocks {
		switch block.Type {
		case "text":
			texts = append(texts, block.Text)
			content = append(content, model.TextContent(block.Text))
		case "image":
			data, err := base64.StdEncoding.DecodeString(block.Data)
			if err != nil {
				return nil, fmt.Errorf("decode prompt image: %w", err)
			}
			content = append(content, model.ImageContent(model.Image{MIMEType: block.MIMEType, Data: data}))
		}
	}
	text := strings.Join(texts, "\n")
	if live.monitor != nil {
		live.resetMonitorTurn()
		live.monitor.StartTurn(text)
	}
	commandName, _, isCommand := parseSlashCommand(text)
	if isCommand {
		if commandName == "compact" {
			if err := r.compact(runCtx, live); err != nil {
				return nil, err
			}
			return map[string]any{"stop_reason": "end_turn"}, nil
		}
		skill, ok := skills.Find(r.projectSkills(live.session.Cwd), commandName)
		if !ok || !skill.UserInvocable {
			return nil, fmt.Errorf("Unknown command: /%s", commandName)
		}
		agentInstance, err := r.newAgent(live)
		if err != nil {
			return nil, err
		}
		commandMessage := model.Message{Role: model.RoleUser, Content: []model.Content{model.TextContent(text)}}
		if err := agentInstance.AppendUserMessage(runCtx, live.session, commandMessage); err != nil {
			return nil, err
		}
		injected := model.Message{Role: model.RoleUser, Content: []model.Content{model.TextContent(skill.Expand())}}
		stop, err := agentInstance.RunTurn(runCtx, live.session, injected)
		if err != nil {
			return nil, err
		}
		return map[string]any{"stop_reason": string(stop)}, nil
	}

	agentInstance, err := r.newAgent(live)
	if err != nil {
		return nil, err
	}
	stop, err := agentInstance.RunTurn(runCtx, live.session, model.Message{Role: model.RoleUser, Content: content})
	if err != nil {
		return nil, err
	}
	return map[string]any{"stop_reason": string(stop)}, nil
}

func parseSlashCommand(text string) (name, args string, ok bool) {
	trimmed := strings.TrimSpace(text)
	if !strings.HasPrefix(trimmed, "/") || len(trimmed) < 2 {
		return "", "", false
	}
	rest := trimmed[1:]
	if index := strings.IndexAny(rest, " \t\r\n"); index >= 0 {
		return rest[:index], strings.TrimSpace(rest[index+1:]), true
	}
	return rest, "", true
}

func (r *Runtime) handleSessionSteer(raw json.RawMessage) (any, error) {
	var params struct {
		SessionID string `json:"session_id"`
		Text      string `json:"text"`
	}
	if err := json.Unmarshal(raw, &params); err != nil {
		return nil, err
	}
	live, err := r.liveSession(params.SessionID)
	if err != nil {
		return nil, err
	}
	live.mu.Lock()
	defer live.mu.Unlock()
	if !live.running {
		return map[string]any{"accepted": false, "delivered": "unsupported"}, nil
	}
	live.steer = append(live.steer, params.Text)
	return map[string]any{"accepted": true, "delivered": "steer"}, nil
}

func (r *Runtime) handleSessionCancel(raw json.RawMessage) (any, error) {
	var params struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal(raw, &params); err != nil {
		return nil, err
	}
	live, err := r.liveSession(params.SessionID)
	if err != nil {
		return nil, err
	}
	live.mu.Lock()
	cancel := live.cancel
	live.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	return map[string]any{"ok": true}, nil
}

func (r *Runtime) handleSessionSetConfig(raw json.RawMessage) (any, error) {
	var params struct {
		SessionID string `json:"session_id"`
		ConfigID  string `json:"config_id"`
		Value     string `json:"value"`
	}
	if err := json.Unmarshal(raw, &params); err != nil {
		return nil, err
	}
	live, err := r.liveSession(params.SessionID)
	if err != nil {
		return nil, err
	}
	live.mu.Lock()
	defer live.mu.Unlock()
	if live.running {
		return nil, fmt.Errorf("Cannot change config while the session is running")
	}
	switch params.ConfigID {
	case "model":
		reference, err := model.ParseReference(params.Value)
		if err != nil {
			return nil, err
		}
		if _, err := r.registry.Resolve(reference); err != nil {
			return nil, err
		}
		if _, err := r.factory.Client(context.Background(), reference); err != nil {
			return nil, err
		}
		live.session.Model = reference
	case "thought_level":
		if !validThinkingLevel(params.Value) {
			return nil, fmt.Errorf("unsupported thinking level %q", params.Value)
		}
		live.session.ThinkingLevel = params.Value
	default:
		return nil, fmt.Errorf("unknown config option %q", params.ConfigID)
	}
	if err := r.sessions.Save(live.session); err != nil {
		return nil, err
	}
	return map[string]any{"config_options": r.configOptions(live.session)}, nil
}

func (r *Runtime) handlePermissionRespond(raw json.RawMessage) (any, error) {
	var params struct {
		SessionID string `json:"session_id"`
		RequestID string `json:"request_id"`
		Decision  string `json:"decision"`
	}
	if err := json.Unmarshal(raw, &params); err != nil {
		return nil, err
	}
	return map[string]any{"ok": r.respondPermission(params.SessionID, params.RequestID, params.Decision)}, nil
}
