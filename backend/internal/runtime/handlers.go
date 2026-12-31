package runtime

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/minetake01/pi-nest/backend/internal/agent"
	"github.com/minetake01/pi-nest/backend/internal/domain"
	"github.com/minetake01/pi-nest/backend/internal/model"
	"github.com/minetake01/pi-nest/backend/internal/operation"
	"github.com/minetake01/pi-nest/backend/internal/project"
	"github.com/minetake01/pi-nest/backend/internal/prompt"
	"github.com/minetake01/pi-nest/backend/internal/serve"
	"github.com/minetake01/pi-nest/backend/internal/skills"
)

func (r *Runtime) handleRequest(ctx context.Context, method string, raw json.RawMessage) (any, error) {
	if operation.All[method].Session {
		var about struct {
			SessionID string `json:"session_id"`
		}
		if err := decodeParams(raw, &about); err != nil {
			return nil, err
		}
		if about.SessionID == "" {
			return nil, domain.Invalid("params.session_id", "it is missing")
		}
		if err := r.ensureRecorded(ctx, about.SessionID); err != nil {
			return nil, err
		}
	}
	switch method {
	case "nodes.models":
		return r.handleModels(ctx, raw)
	case "nodes.settings":
		return r.settingsView(), nil
	case "nodes.update_settings":
		return r.handleUpdateSettings(raw)
	case "nodes.set_project_folder":
		return r.handleSetProjectFolder(ctx, raw)
	case "nodes.list_folders":
		return r.handleListFolders(raw)
	case "nodes.commands":
		return r.handleCommands(raw)
	case "nodes.set_defaults":
		return r.handleSetDefaults(raw)
	case "sessions.create":
		return r.handleSessionCreate(ctx, raw)
	case "sessions.prompt":
		return r.handleSessionPrompt(ctx, raw)
	case "sessions.steer":
		return r.handleSessionSteer(raw)
	case "sessions.cancel":
		return r.handleSessionCancel(raw)
	case "sessions.set_config":
		return r.handleSessionSetConfig(raw)
	case "sessions.get_config":
		return r.handleSessionGetConfig(raw)
	case "sessions.context":
		return r.handleSessionContext(raw)
	case "sessions.context_usage":
		return r.handleSessionContextUsage(raw)
	case "sessions.record_speech":
		return r.handleRecordSpeech(ctx, raw)
	case "permissions.respond":
		return r.handlePermissionRespond(raw)
	case "jobs.stop":
		return r.handleJobStop(raw)
	default:
		if result, ok, err := r.handleVoice(ctx, method, raw); ok {
			return result, err
		}
		if name, ok := strings.CutPrefix(method, "nodes."); ok {
			if result, ok, err := r.models.Handle(ctx, name, raw); ok {
				return result, err
			}
		}
		return nil, serve.Unknown(method)
	}
}

// handleModels lists the chat models with the defaults, or the models that
// answer decision questions.
func (r *Runtime) handleModels(ctx context.Context, raw json.RawMessage) (any, error) {
	var params struct {
		Kind string `json:"kind"`
	}
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
	}
	switch params.Kind {
	case "":
		return r.nodeModels(), nil
	case "decision":
		models, err := r.models.DecisionModels(ctx)
		result := map[string]any{"models": models, "connections": r.models.Connections(true)}
		if err != nil {
			// The other models can still be chosen, and any can be entered.
			result["problem"] = err.Error()
		}
		return result, nil
	default:
		return nil, fmt.Errorf("unknown kind of models %q", params.Kind)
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
	reference, err := r.models.Usable(params.Model)
	if err != nil {
		return nil, err
	}
	if params.ThinkingLevel != nil && !model.IsThinkingLevel(*params.ThinkingLevel) {
		return nil, unknownThinkingLevel(*params.ThinkingLevel)
	}
	if err := r.changeNodeSettings(func(settings *nodeSettings) {
		settings.DefaultModel = reference.String()
		if params.ThinkingLevel != nil {
			settings.ThinkingLevel = *params.ThinkingLevel
		}
	}); err != nil {
		return nil, err
	}
	return map[string]any{
		"provider":       reference.Connection(),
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
		return nil, errors.New("プロジェクトが指定されていません")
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
	if err := r.publishStatus(); err != nil {
		return nil, err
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
		Cwd string `json:"local_path"`
		// ProjectID starts in the folder this node knows for the project.
		ProjectID     string `json:"project_id"`
		Model         string `json:"model"`
		ThinkingLevel string `json:"thinking_level"`
		NoMemory      bool   `json:"no_memory"`
	}
	if err := json.Unmarshal(raw, &params); err != nil {
		return nil, fmt.Errorf("invalid session create params: %w", err)
	}
	sessionID, err := domain.NewUUIDv7()
	if err != nil {
		return nil, err
	}
	cwd := params.Cwd
	if params.ProjectID != "" {
		if cwd != "" {
			return nil, fmt.Errorf("at most one of local_path or project_id is allowed")
		}
		if cwd, err = r.projects.Folder(params.ProjectID); err != nil {
			return nil, err
		}
	}
	if cwd == "" {
		cwd = filepath.Join(r.config.StateDir, "workspaces", sessionID)
		if err := os.MkdirAll(cwd, 0o700); err != nil {
			return nil, fmt.Errorf("作業用のフォルダを作れません: %w", err)
		}
	} else if info, err := os.Stat(cwd); err != nil || !info.IsDir() {
		return nil, fmt.Errorf("ノード %s に %s というフォルダはありません", r.config.NodeID, cwd)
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
		// The project is offered for the next session.
		if err := r.publishStatus(); err != nil {
			return nil, err
		}
	}
	modelString := params.Model
	if modelString == "" {
		modelString = nodeCfg.DefaultModel
	}
	if modelString == "" {
		return nil, errors.New("このノードには既定のモデルが設定されていません。設定 → モデル で選んでください")
	}
	reference, err := model.ParseReference(modelString)
	if err != nil {
		return nil, err
	}
	session := agent.NewSession(sessionID, r.config.NodeID, cwd, projectID, reference)
	session.ThinkingLevel = nodeCfg.ThinkingLevel
	if params.ThinkingLevel != "" {
		if !model.IsThinkingLevel(params.ThinkingLevel) {
			return nil, unknownThinkingLevel(params.ThinkingLevel)
		}
		session.ThinkingLevel = params.ThinkingLevel
	}
	if err := r.sessions.Save(session); err != nil {
		return nil, err
	}
	if err := r.recordSession(ctx, domain.Session{SessionID: sessionID, ProjectID: projectID, Cwd: &cwd, CreatedAt: domain.Timestamp(session.CreatedAt), NoMemory: params.NoMemory}); err != nil {
		return nil, err
	}
	if _, err := r.liveSession(sessionID); err != nil {
		return nil, err
	}
	return map[string]any{
		"session_id": sessionID,
		"project_id": projectID,
		"cwd":        cwd,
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
	runCtx, ok := r.begin(live)
	live.mu.Unlock()
	if !ok {
		return nil, errors.New("このセッションでは、すでにターンが動いています")
	}
	// Whoever continues a session wants it back among the others.
	err = r.recordDB.SetSessionArchived(ctx, params.SessionID, false)
	r.record.SessionsChanged()
	var stop model.StopReason
	if err == nil {
		stop, err = r.prompt(runCtx, live, params.Blocks)
	}
	r.end(live, true, stop, err)
	r.wake(live)
	if err != nil {
		return nil, err
	}
	return map[string]any{"stop_reason": string(stop)}, nil
}

// prompt runs the turn that answers what the user sent.
func (r *Runtime) prompt(ctx context.Context, live *liveSession, blocks []promptBlock) (model.StopReason, error) {
	texts := make([]string, 0)
	content := make([]model.Content, 0)
	for _, block := range blocks {
		switch block.Type {
		case "text":
			texts = append(texts, block.Text)
			content = append(content, model.TextContent(block.Text))
		case "image":
			data, err := base64.StdEncoding.DecodeString(block.Data)
			if err != nil {
				return "", fmt.Errorf("添付した画像を読めません: %w", err)
			}
			content = append(content, model.ImageContent(model.Image{Name: block.Name, MIMEType: block.MIMEType, Data: data}))
		}
	}
	text := strings.Join(texts, "\n")
	commandName, _, isCommand := parseSlashCommand(text)
	if isCommand {
		if len(content) != len(texts) {
			return "", fmt.Errorf("/%s には画像を添付できません", commandName)
		}
		if commandName == "compact" {
			live.mu.Lock()
			live.steerable = false
			live.mu.Unlock()
			agentInstance, err := r.newAgent(live)
			if err != nil {
				return "", err
			}
			if err := agentInstance.Compact(ctx, live.session); err != nil {
				if ctx.Err() != nil {
					return model.StopCancelled, nil
				}
				return "", err
			}
			return model.StopEndTurn, nil
		}
		skill, ok := skills.Find(r.skillsIn(live.session.Cwd), commandName)
		if !ok || !skill.UserInvocable {
			return "", fmt.Errorf("/%s というコマンドはありません", commandName)
		}
		// The user said the command, not the skill: the skill follows it as a
		// supplement, so the log does not hold it as the user's words.
		live.mu.Lock()
		live.supplements = append([]agent.Supplement{{Origin: model.OriginSkill, Text: skill.Invoked()}}, live.supplements...)
		live.mu.Unlock()
	}

	if err := r.startMonitor(live, text); err != nil {
		return "", err
	}
	agentInstance, err := r.newAgent(live)
	if err != nil {
		return "", err
	}
	return agentInstance.RunTurn(ctx, live.session, model.Message{Role: model.RoleUser, Content: content})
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
		return map[string]any{"accepted": false}, nil
	}
	live.steer = append(live.steer, params.Text)
	return map[string]any{"accepted": true}, nil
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

// handleSessionSetConfig changes only the fields that are present.
func (r *Runtime) handleSessionSetConfig(raw json.RawMessage) (any, error) {
	var params struct {
		SessionID     string  `json:"session_id"`
		Model         *string `json:"model"`
		ThinkingLevel *string `json:"thinking_level"`
	}
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
	}
	live, err := r.liveSession(params.SessionID)
	if err != nil {
		return nil, err
	}
	live.mu.Lock()
	defer live.mu.Unlock()
	if live.running {
		return nil, errors.New("ターンが動いている間は、モデルと思考の設定を変えられません")
	}
	reference, level := live.session.Model, live.session.ThinkingLevel
	if params.Model != nil {
		if reference, err = r.models.Usable(*params.Model); err != nil {
			return nil, err
		}
	}
	if params.ThinkingLevel != nil {
		if level = *params.ThinkingLevel; !model.IsThinkingLevel(level) {
			return nil, unknownThinkingLevel(level)
		}
	}
	live.session.Model, live.session.ThinkingLevel = reference, level
	if err := r.sessions.Save(live.session); err != nil {
		return nil, err
	}
	return r.runConfig(live.session), nil
}

func unknownThinkingLevel(level string) error {
	return fmt.Errorf("思考の設定 %q は使えません", level)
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
	return r.runConfig(live.session), nil
}

// handleSessionContext returns the context log. The contents it refers to are
// read from the write-once store by digest.
func (r *Runtime) handleSessionContext(raw json.RawMessage) (any, error) {
	var params struct {
		SessionID string `json:"session_id"`
	}
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
	}
	records, err := r.sessions.ReadContext(params.SessionID)
	if err != nil {
		return nil, err
	}
	return map[string]any{"records": records}, nil
}

// handleSessionContextUsage says how full the context is, also during a turn.
func (r *Runtime) handleSessionContextUsage(raw json.RawMessage) (any, error) {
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
	agentInstance, err := r.newAgent(live)
	if err != nil {
		return nil, err
	}
	session := live.view()
	return agentInstance.Usage(session, prompt.Sections(r.place(session)))
}

func (r *Runtime) handleCommands(raw json.RawMessage) (any, error) {
	var params struct {
		LocalPath string `json:"local_path"`
	}
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
	}
	return map[string]any{"commands": skills.Commands(r.skillsIn(params.LocalPath))}, nil
}

func (r *Runtime) handlePermissionRespond(raw json.RawMessage) (any, error) {
	var params struct {
		SessionID string `json:"session_id"`
		RequestID string `json:"request_id"`
		Request   string `json:"request"`
		Decision  string `json:"decision"`
	}
	if err := json.Unmarshal(raw, &params); err != nil {
		return nil, err
	}
	return map[string]any{"ok": r.respondPermission(params.SessionID, params.RequestID, params.Request, params.Decision)}, nil
}

func decodeParams(raw json.RawMessage, target any) error {
	if len(raw) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, target); err != nil {
		return fmt.Errorf("invalid params: %w", err)
	}
	return nil
}
