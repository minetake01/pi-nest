package runtime

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/minetake01/pi-nest/node/internal/agent"
	"github.com/minetake01/pi-nest/node/internal/hub"
	"github.com/minetake01/pi-nest/node/internal/model"
	"github.com/minetake01/pi-nest/node/internal/project"
	"github.com/minetake01/pi-nest/node/internal/skills"
)

func (r *Runtime) handleRequest(ctx context.Context, method string, raw json.RawMessage) (any, error) {
	switch method {
	case "agent.node_models":
		return r.nodeModels(), nil
	case "agent.node_settings":
		return r.settingsView(), nil
	case "agent.node_update_settings":
		return r.handleUpdateSettings(ctx, raw)
	case "agent.node_set_provider":
		return r.handleSetProvider(raw)
	case "agent.node_remove_provider":
		return r.handleRemoveProvider(raw)
	case "agent.node_set_manual_model":
		return r.handleSetManualModel(raw)
	case "agent.node_remove_manual_model":
		return r.handleRemoveManualModel(raw)
	case "agent.node_set_project_folder":
		return r.handleSetProjectFolder(ctx, raw)
	case "agent.node_list_folders":
		return r.handleListFolders(raw)
	case "agent.node_commands":
		return r.handleCommands(raw)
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
	case "agent.session_get_config":
		return r.handleSessionGetConfig(raw)
	case "agent.session_snapshots":
		return r.handleSessionSnapshots(raw)
	case "agent.permission_respond":
		return r.handlePermissionRespond(raw)
	case "agent.sidecar_status":
		return r.sidecarStatus(ctx)
	case "agent.sidecar_install":
		return r.sidecarInstall(ctx)
	case "agent.sidecar_start":
		return r.sidecarStart(ctx)
	case "agent.sidecar_update":
		return r.sidecarUpdate(ctx)
	case "agent.sidecar_credentials":
		return r.sidecarCredentials(ctx)
	case "agent.sidecar_delete_credential":
		var params struct {
			Name string `json:"name"`
		}
		if err := decodeParams(raw, &params); err != nil {
			return nil, err
		}
		return r.sidecarDeleteCredential(ctx, params.Name)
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
	reference, err := r.usableModel(params.Model)
	if err != nil {
		return nil, err
	}
	if params.ThinkingLevel != nil && !validThinkingLevel(*params.ThinkingLevel) {
		return nil, fmt.Errorf("unsupported thinking level %q", *params.ThinkingLevel)
	}
	if err := r.changeNodeSettings(func(settings *nodeSettings) {
		settings.DefaultModel = reference.ProtocolString()
		if params.ThinkingLevel != nil {
			settings.ThinkingLevel = *params.ThinkingLevel
		}
	}); err != nil {
		return nil, err
	}
	return map[string]any{
		"provider":       string(reference.Backend) + ":" + reference.Provider,
		"model":          reference.Model,
		"thinking_level": r.nodeConfig().ThinkingLevel,
	}, nil
}

// handleSetProjectFolder sets or, with a null path, removes where new sessions
// of a project begin on this node. Existing sessions keep their folder.
func (r *Runtime) handleSetProjectFolder(ctx context.Context, raw json.RawMessage) (any, error) {
	var params struct {
		ProjectID string  `json:"project_id"`
		LocalPath *string `json:"local_path"`
	}
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
	}
	if params.ProjectID == "" {
		return nil, fmt.Errorf("project_id is required")
	}
	var err error
	if params.LocalPath == nil {
		err = r.projects.ClearFolder(params.ProjectID)
	} else {
		err = r.projects.SetFolder(ctx, params.ProjectID, *params.LocalPath)
	}
	if err != nil {
		return nil, err
	}
	if r.transport != nil {
		if err := r.transport.PublishStatus(ctx); err != nil {
			return nil, err
		}
	}
	return map[string]any{"ok": true}, nil
}

// handleListFolders lets a person on another machine walk to a folder here.
func (r *Runtime) handleListFolders(raw json.RawMessage) (any, error) {
	var params struct {
		LocalPath *string `json:"local_path"`
	}
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
	}
	return project.ListFolders(params.LocalPath)
}

func (r *Runtime) handleSessionCreate(ctx context.Context, raw json.RawMessage) (any, error) {
	var params struct {
		Cwd           string `json:"cwd"`
		ProjectID     string `json:"project_id"`
		Model         string `json:"model"`
		ThinkingLevel string `json:"thinking_level"`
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
	} else if info, err := os.Stat(cwd); err != nil || !info.IsDir() {
		return nil, fmt.Errorf("%s is not a folder on node %s", cwd, r.config.NodeID)
	}
	nodeCfg := r.nodeConfig()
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
		if r.transport != nil {
			// The Hub offers known projects for the next session.
			if err := r.transport.PublishStatus(ctx); err != nil {
				return nil, err
			}
		}
	}
	modelString := params.Model
	if modelString == "" {
		modelString = nodeCfg.DefaultModel
	}
	if modelString == "" {
		return nil, fmt.Errorf("No default model is configured for this node")
	}
	reference, err := model.ParseReference(modelString)
	if err != nil {
		return nil, err
	}
	session := agent.NewSession(sessionID, r.config.NodeID, cwd, projectID, reference)
	session.ThinkingLevel = nodeCfg.ThinkingLevel
	if params.ThinkingLevel != "" {
		if !validThinkingLevel(params.ThinkingLevel) {
			return nil, fmt.Errorf("unsupported thinking level %q", params.ThinkingLevel)
		}
		session.ThinkingLevel = params.ThinkingLevel
	}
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
		"available_commands": skills.Commands(r.projectSkills(cwd)),
	}, nil
}

type promptBlock struct {
	Type     string `json:"type"`
	Name     string `json:"name"`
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
	live.steerable = true
	runCtx, cancel := context.WithCancel(context.Background())
	live.cancel = cancel
	live.mu.Unlock()
	defer func() {
		cancel()
		live.mu.Lock()
		live.running = false
		live.steerable = false
		live.steer, live.supplements = nil, nil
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
			content = append(content, model.ImageContent(model.Image{Name: block.Name, MIMEType: block.MIMEType, Data: data}))
		}
	}
	text := strings.Join(texts, "\n")
	monitor, err := r.startMonitor(live, text)
	if err != nil {
		return nil, err
	}
	if monitor != nil {
		defer monitor.Close()
	}
	commandName, _, isCommand := parseSlashCommand(text)
	if isCommand {
		if len(content) != len(texts) {
			return nil, fmt.Errorf("/%s does not take attachments", commandName)
		}
		if commandName == "compact" {
			live.mu.Lock()
			live.steerable = false
			live.mu.Unlock()
			if err := r.compact(runCtx, live); err != nil {
				if runCtx.Err() != nil {
					return map[string]any{"stop_reason": string(model.StopCancelled)}, nil
				}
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
	if !live.steerable {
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
		reference, err := r.usableModel(params.Value)
		if err != nil {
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

// handleSessionGetConfig lets a client that did not create the session show
// the model and thinking level it will run with.
func (r *Runtime) handleSessionGetConfig(raw json.RawMessage) (any, error) {
	var params struct {
		SessionID string `json:"session_id"`
	}
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
	}
	live, err := r.liveSession(params.SessionID)
	if err != nil {
		return nil, err
	}
	return map[string]any{"config_options": r.configOptions(live.session)}, nil
}

// handleSessionSnapshots lists the recorded model calls. Their contents are
// read from the Hub's write-once store by digest.
func (r *Runtime) handleSessionSnapshots(raw json.RawMessage) (any, error) {
	var params struct {
		SessionID string `json:"session_id"`
	}
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
	}
	records, err := r.sessions.ReadSnapshots(params.SessionID)
	if err != nil {
		return nil, err
	}
	if records == nil {
		records = []agent.SnapshotRecord{}
	}
	return map[string]any{"snapshots": records}, nil
}

func (r *Runtime) handleCommands(raw json.RawMessage) (any, error) {
	var params struct {
		LocalPath string `json:"local_path"`
	}
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
	}
	return map[string]any{"commands": skills.Commands(r.projectSkills(params.LocalPath))}, nil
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
