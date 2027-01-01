package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/minetake01/pod-harness/backend/internal/agent"
	"github.com/minetake01/pod-harness/backend/internal/domain"
	"github.com/minetake01/pod-harness/backend/internal/model"
	"github.com/minetake01/pod-harness/backend/internal/operation"
	"github.com/minetake01/pod-harness/backend/internal/project"
	"github.com/minetake01/pod-harness/backend/internal/serve"
	"github.com/minetake01/pod-harness/backend/internal/skills"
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
	case "sessions.move":
		return r.handleSessionMove(ctx, raw)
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
		return nil, domain.Invalid("params.kind", fmt.Sprintf("there are no %q models", params.Kind))
	}
}

func (r *Runtime) handleSetDefaults(raw json.RawMessage) (any, error) {
	var params struct {
		Model         string  `json:"model"`
		ThinkingLevel *string `json:"thinking_level"`
	}
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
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
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
	}
	sessionID, err := domain.NewUUIDv7()
	if err != nil {
		return nil, err
	}
	var cwd string
	var projectID *string
	if params.ProjectID == "" && params.Cwd == "" {
		cwd = filepath.Join(r.config.StateDir, "workspaces", sessionID)
		if err := os.MkdirAll(cwd, 0o700); err != nil {
			return nil, fmt.Errorf("作業用のフォルダを作れません: %w", err)
		}
	} else if cwd, projectID, err = r.workplace(ctx, params.ProjectID, params.Cwd); err != nil {
		return nil, err
	}
	nodeCfg := r.nodeConfig()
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
	if _, err := r.live.Get(sessionID); err != nil {
		return nil, err
	}
	return map[string]any{
		"session_id": sessionID,
		"project_id": projectID,
		"cwd":        cwd,
	}, nil
}

// workplace finds the folder of a project, or the project of a folder.
func (r *Runtime) workplace(ctx context.Context, projectID, folder string) (string, *string, error) {
	if (projectID == "") == (folder == "") {
		return "", nil, domain.Invalid("params", "exactly one of local_path or project_id is needed")
	}
	if projectID != "" {
		var err error
		if folder, err = r.projects.Folder(projectID); err != nil {
			return "", nil, err
		}
	}
	if info, err := os.Stat(folder); err != nil || !info.IsDir() {
		return "", nil, fmt.Errorf("ノード %s に %s というフォルダはありません", r.config.NodeID, folder)
	}
	if projectID != "" {
		return folder, &projectID, nil
	}
	resolved, err := r.projects.Resolve(ctx, folder)
	if err != nil {
		return "", nil, err
	}
	// The project is offered for the next session.
	return folder, resolved, r.publishStatus()
}

// handleSessionMove gives a session another project, and with it the folder it
// works in. The next turn tells the model.
func (r *Runtime) handleSessionMove(ctx context.Context, raw json.RawMessage) (any, error) {
	var params struct {
		SessionID string `json:"session_id"`
		Cwd       string `json:"local_path"`
		ProjectID string `json:"project_id"`
	}
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
	}
	session, err := r.live.Get(params.SessionID)
	if err != nil {
		return nil, err
	}
	cwd, projectID, err := r.workplace(ctx, params.ProjectID, params.Cwd)
	if err != nil {
		return nil, err
	}
	gitHead := project.GitHead(cwd)
	if err := session.Change(func(stored *agent.Session) error {
		before := *stored
		stored.ProjectID, stored.Cwd = projectID, cwd
		if err := r.sessions.Save(stored); err != nil {
			return err
		}
		if err := r.recordDB.MoveSession(ctx, params.SessionID, projectID, &cwd); err != nil {
			return errors.Join(err, r.sessions.Save(&before))
		}
		session.Place(projectID, gitHead)
		return nil
	}); err != nil {
		return nil, err
	}
	r.record.SessionsChanged()
	return map[string]any{"project_id": projectID, "cwd": cwd}, nil
}

func (r *Runtime) handleSessionPrompt(ctx context.Context, raw json.RawMessage) (any, error) {
	var params struct {
		SessionID string        `json:"session_id"`
		Blocks    []promptBlock `json:"blocks"`
	}
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
	}
	session, err := r.live.Get(params.SessionID)
	if err != nil {
		return nil, err
	}
	stop, err := r.live.Turn(session, func(turn context.Context) (model.StopReason, error) {
		// Whoever continues a session wants it back among the others.
		if err := r.recordDB.SetSessionArchived(ctx, params.SessionID, false); err != nil {
			return "", err
		}
		r.record.SessionsChanged()
		return r.prompt(turn, session, params.Blocks)
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"stop_reason": string(stop)}, nil
}

func (r *Runtime) handleSessionSteer(raw json.RawMessage) (any, error) {
	var params struct {
		SessionID string `json:"session_id"`
		Text      string `json:"text"`
	}
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
	}
	session, err := r.live.Get(params.SessionID)
	if err != nil {
		return nil, err
	}
	return map[string]any{"accepted": session.Steer(params.Text)}, nil
}

func (r *Runtime) handleSessionCancel(raw json.RawMessage) (any, error) {
	var params struct {
		SessionID string `json:"session_id"`
	}
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
	}
	session, err := r.live.Get(params.SessionID)
	if err != nil {
		return nil, err
	}
	session.Cancel()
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
	session, err := r.live.Get(params.SessionID)
	if err != nil {
		return nil, err
	}
	if err := session.Change(func(stored *agent.Session) error {
		if params.Model != nil {
			reference, err := r.models.Usable(*params.Model)
			if err != nil {
				return err
			}
			stored.Model = reference
		}
		if params.ThinkingLevel != nil {
			if !model.IsThinkingLevel(*params.ThinkingLevel) {
				return unknownThinkingLevel(*params.ThinkingLevel)
			}
			stored.ThinkingLevel = *params.ThinkingLevel
		}
		return r.sessions.Save(stored)
	}); err != nil {
		return nil, err
	}
	return r.runConfig(session.View()), nil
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
	session, err := r.live.Get(params.SessionID)
	if err != nil {
		return nil, err
	}
	return r.runConfig(session.View()), nil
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
	session, err := r.live.Get(params.SessionID)
	if err != nil {
		return nil, err
	}
	reader, err := r.newAgent(session)
	if err != nil {
		return nil, err
	}
	return reader.Usage(session.View())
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

func decodeParams(raw json.RawMessage, target any) error {
	if len(raw) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, target); err != nil {
		return domain.Invalid("params", err.Error())
	}
	return nil
}
