package runtime

import (
	"context"
	"encoding/base64"
	"fmt"
	"strings"

	"github.com/minetake01/pod-harness/backend/internal/agent"
	"github.com/minetake01/pod-harness/backend/internal/domain"
	"github.com/minetake01/pod-harness/backend/internal/live"
	"github.com/minetake01/pod-harness/backend/internal/model"
	"github.com/minetake01/pod-harness/backend/internal/project"
	"github.com/minetake01/pod-harness/backend/internal/prompt"
	"github.com/minetake01/pod-harness/backend/internal/skills"
)

// What a turn does on this node. When there is one is for the package live.

func (r *Runtime) loadSession(id string) (*live.Session, error) {
	session, err := r.sessions.Load(id)
	if err != nil {
		return nil, fmt.Errorf("セッション %s を読めません: %w", id, err)
	}
	return live.NewSession(session, &live.Recorder{Log: r.record, SessionID: id, Meta: domain.EventMeta{
		NodeID: r.config.NodeID, HostOS: r.config.HostOS, ProjectID: session.ProjectID, GitHead: project.GitHead(session.Cwd),
	}}, r.knownMemories(session)), nil
}

func (r *Runtime) turnStarted(sessionID string) {
	r.tellTurn(sessionID)
	r.record.SessionsChanged()
}

func (r *Runtime) tellTurn(sessionID string) {
	r.tellHub("session.turn_started", map[string]any{"session_id": sessionID})
}

// turnSettled tells the GUIs only of a turn that none of them asked for: the
// others get it as the answer.
func (r *Runtime) turnSettled(sessionID string, asked bool, stop model.StopReason, err error) {
	params := map[string]any{"session_id": sessionID}
	if err != nil {
		params["error"] = err.Error()
	} else {
		params["stop_reason"] = string(stop)
	}
	r.tellHub("session.turn_settled", params)
	if !asked {
		r.record.Tell(sessionID, "session.turn_settled", params)
	}
	r.record.SessionsChanged()
}

func (r *Runtime) resume(ctx context.Context, session *live.Session) (model.StopReason, error) {
	stop, err := r.run(ctx, session, "", nil, (*agent.Agent).Resume)
	if err != nil {
		r.logger(fmt.Sprintf("[jobs] continue session %s: %v", session.ID, err))
	}
	return stop, err
}

// run lets an agent work on the session, watched by the Session Monitor, which
// is told what the user asked.
func (r *Runtime) run(ctx context.Context, session *live.Session, request string, images []model.Image,
	work func(*agent.Agent, context.Context, *agent.Session) (model.StopReason, error),
) (model.StopReason, error) {
	if err := r.startMonitor(session, request, images); err != nil {
		return "", err
	}
	worker, err := r.newAgent(session)
	if err != nil {
		return "", err
	}
	return work(worker, ctx, session.Owned())
}

func (r *Runtime) newAgent(session *live.Session) (*agent.Agent, error) {
	return agent.NewAgent(agent.Options{
		Sessions:     r.sessions,
		Snapshots:    r.snapshots,
		Tools:        r.toolbox,
		ClientFor:    r.models.Client,
		Limits:       r.models.Limits,
		Price:        r.models.Price,
		Approval:     r,
		Spills:       r.spills,
		Jobs:         r.background,
		Output:       r.output,
		Sink:         session.Sink(r.record.Tell),
		Instructions: func(session *agent.Session) []prompt.Section { return prompt.Sections(r.place(session)) },
		Supplements:  func(*agent.Session) []agent.Supplement { return session.TakeSupplements() },
		Steer:        func(*agent.Session) []model.Message { return session.TakeSteering() },
		SteerPending: session.GoesOn,
	})
}

type promptBlock struct {
	Type     string `json:"type"`
	Name     string `json:"name"`
	Text     string `json:"text"`
	Data     string `json:"data"`
	MIMEType string `json:"mime_type"`
}

func contentOf(blocks []promptBlock) (text string, content []model.Content, err error) {
	texts := []string{}
	for _, block := range blocks {
		switch block.Type {
		case "text":
			texts = append(texts, block.Text)
			content = append(content, model.TextContent(block.Text))
		case "image":
			data, err := base64.StdEncoding.DecodeString(block.Data)
			if err != nil {
				return "", nil, fmt.Errorf("添付した画像を読めません: %w", err)
			}
			content = append(content, model.ImageContent(model.Image{Name: block.Name, MIMEType: block.MIMEType, Data: data}))
		}
	}
	return strings.Join(texts, "\n"), content, nil
}

// prompt runs the turn that answers what the user sent.
func (r *Runtime) prompt(ctx context.Context, session *live.Session, blocks []promptBlock) (model.StopReason, error) {
	text, content, err := contentOf(blocks)
	if err != nil {
		return "", err
	}
	images := []model.Image{}
	for _, part := range content {
		if part.Type == model.ContentImage {
			images = append(images, *part.Image)
		}
	}
	if name, ok := slashCommand(text); ok {
		if len(images) > 0 {
			return "", fmt.Errorf("/%s には画像を添付できません", name)
		}
		if name == "compact" {
			return r.compact(ctx, session)
		}
		skill, ok := skills.Find(r.skillsIn(session.View().Cwd), name)
		if !ok || !skill.UserInvocable {
			return "", fmt.Errorf("/%s というコマンドはありません", name)
		}
		// The user said the command, not the skill: the skill follows it as a
		// supplement, so the log does not hold it as the user's words.
		session.AddSkill(skill.Invoked())
	}
	return r.run(ctx, session, text, images, func(worker *agent.Agent, ctx context.Context, session *agent.Session) (model.StopReason, error) {
		return worker.RunTurn(ctx, session, model.Message{Role: model.RoleUser, Content: content})
	})
}

func (r *Runtime) compact(ctx context.Context, session *live.Session) (model.StopReason, error) {
	session.RefuseSteering()
	worker, err := r.newAgent(session)
	if err != nil {
		return "", err
	}
	if err := worker.Compact(ctx, session.Owned()); err != nil {
		if ctx.Err() != nil {
			return model.StopCancelled, nil
		}
		return "", err
	}
	return model.StopEndTurn, nil
}

// slashCommand is the name of the command that a text begins with.
func slashCommand(text string) (name string, ok bool) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(text), "/")
	if fields := strings.Fields(rest); ok && len(fields) > 0 && strings.HasPrefix(rest, fields[0]) {
		return fields[0], true
	}
	return "", false
}
