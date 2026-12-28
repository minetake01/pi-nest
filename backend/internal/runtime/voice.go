package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/minetake01/pi-nest/backend/internal/model"
	"github.com/minetake01/pi-nest/backend/internal/modelhost"
	"github.com/minetake01/pi-nest/backend/internal/voice"
)

// localVoice stands where a reference to a provider's model has its connection.
const localVoice = "local"

// voiceSettings say how this node turns speech into text. Model is empty until
// someone chooses one.
type voiceSettings struct {
	Model    string `json:"model"`
	Language string `json:"language"`
	// Smart is asked only of a model that knows it.
	Smart bool         `json:"smart"`
	Terms []model.Term `json:"terms"`
}

func (r *Runtime) voiceConfig() voiceSettings {
	if saved := r.nodeConfig().Voice; saved != nil {
		return *saved
	}
	return voiceSettings{Language: "ja", Terms: []model.Term{}}
}

func (r *Runtime) changeVoice(edit func(*voiceSettings)) error {
	return r.changeNodeSettings(func(settings *nodeSettings) {
		changed := voiceSettings{Language: "ja", Terms: []model.Term{}}
		if settings.Voice != nil {
			changed = *settings.Voice
		}
		edit(&changed)
		settings.Voice = &changed
	})
}

func (r *Runtime) openVoice() {
	r.voice = voice.Open(filepath.Join(r.config.StateDir, "voice"), r.logger)
	r.voice.Installed = func(id string) {
		// Who downloads a first model wants to use it.
		if r.voiceConfig().Model != "" {
			return
		}
		if err := r.changeVoice(func(settings *voiceSettings) { settings.Model = localVoice + "/" + id }); err != nil {
			r.logger(fmt.Sprintf("[voice] %v", err))
		}
	}
	if r.voice.Status().Version == "" {
		return
	}
	// As with the sidecar, only the check is automatic.
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := r.voice.CheckUpdate(ctx); err != nil {
			r.logger(fmt.Sprintf("[voice] update check failed: %v", err))
		}
	}()
}

// transcriber returns what the reference names, with the id the model has there.
func (r *Runtime) transcriber(ctx context.Context, value string) (client model.Transcriber, id string, smart bool, err error) {
	if id, ok := strings.CutPrefix(value, localVoice+"/"); ok {
		return r.voice, id, false, r.voice.Usable(id)
	}
	reference, err := model.ParseReference(value)
	if err != nil {
		return nil, "", false, err
	}
	client, how, err := r.models.Transcriber(ctx, reference)
	return client, reference.Model, how.Smart, err
}

// handleVoice runs what a person asks about speech. It reports false for an
// operation that is not about it.
func (r *Runtime) handleVoice(ctx context.Context, method string, raw json.RawMessage) (any, bool, error) {
	var params struct {
		Model string `json:"model"`
	}
	view := func(err error) (any, bool, error) {
		if err != nil {
			return nil, true, err
		}
		return r.voiceView(), true, nil
	}
	var err error
	switch method {
	case "agent.node_voice":
		return view(nil)
	case "agent.node_voice_save":
		return view(r.saveVoice(ctx, raw))
	case "agent.node_voice_install":
		if err = decodeParams(raw, &params); err == nil {
			err = r.voice.Install(params.Model)
		}
		return view(err)
	case "agent.node_voice_cancel":
		r.voice.Cancel()
		return view(nil)
	case "agent.node_voice_check_update":
		return view(r.voice.CheckUpdate(ctx))
	case "agent.node_voice_remove":
		if err = decodeParams(raw, &params); err == nil {
			err = r.voice.Remove(params.Model)
		}
		if err == nil && r.voiceConfig().Model == localVoice+"/"+params.Model {
			err = r.changeVoice(func(settings *voiceSettings) { settings.Model = "" })
		}
		return view(err)
	case "agent.node_voice_prepare":
		result, err := r.prepareVoice(ctx)
		return result, true, err
	case "agent.node_voice_terms":
		result, err := r.voiceTerms(ctx, raw)
		return result, true, err
	case "agent.node_voice_transcribe":
		result, err := r.transcribe(ctx, raw)
		return result, true, err
	}
	return nil, false, nil
}

// voiceConnection says also whether its models know the Smart mode.
type voiceConnection struct {
	modelhost.Connection
	Smart bool `json:"smart"`
}

func (r *Runtime) voiceView() map[string]any {
	status := r.voice.Status()
	models := []modelhost.Entry{}
	for _, item := range status.Models {
		if item.Installed && status.Version != "" {
			models = append(models, modelhost.Entry{Provider: localVoice, ID: item.ID, Name: item.Name, ThinkingLevels: []string{}})
		}
	}
	connections := []voiceConnection{}
	for _, connection := range r.models.TranscriptionConnections() {
		_, id, _ := strings.Cut(connection.ID, ":")
		provider, _ := model.FindProvider(id)
		how := *provider.Transcription
		connections = append(connections, voiceConnection{connection, how.Smart})
		if how.Model != "" {
			models = append(models, modelhost.Entry{Provider: connection.ID, ID: how.Model, Name: how.Name, ThinkingLevels: []string{}})
		}
	}
	return map[string]any{"settings": r.voiceConfig(), "models": models, "connections": connections, "local": status}
}

func (r *Runtime) saveVoice(ctx context.Context, raw json.RawMessage) error {
	var next voiceSettings
	if err := decodeParams(raw, &next); err != nil {
		return err
	}
	if next.Model != "" {
		if _, _, _, err := r.transcriber(ctx, next.Model); err != nil {
			return err
		}
	}
	terms := []model.Term{}
	for _, term := range next.Terms {
		term.Text, term.Reading = strings.TrimSpace(term.Text), strings.TrimSpace(term.Reading)
		if term.Text != "" {
			terms = append(terms, term)
		}
	}
	next.Terms = terms
	return r.changeVoice(func(settings *voiceSettings) { *settings = next })
}

// prepareVoice says at once what the next recording will meet, and loads a
// local model meanwhile.
func (r *Runtime) prepareVoice(ctx context.Context) (any, error) {
	settings := r.voiceConfig()
	if settings.Model == "" {
		return map[string]any{"ready": false, "edits": false}, nil
	}
	_, id, smart, err := r.transcriber(ctx, settings.Model)
	if err != nil {
		return nil, err
	}
	if strings.HasPrefix(settings.Model, localVoice+"/") {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
			defer cancel()
			if err := r.voice.Prepare(ctx, id); err != nil {
				// The transcription meets the same failure and reports it.
				r.logger(fmt.Sprintf("[voice] prepare: %v", err))
			}
		}()
	}
	return map[string]any{"ready": true, "edits": smart && settings.Smart}, nil
}

func (r *Runtime) transcribe(ctx context.Context, raw json.RawMessage) (any, error) {
	var params struct {
		Audio      []byte       `json:"audio"`
		Terms      []model.Term `json:"terms"`
		SourceText string       `json:"source_text"`
	}
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
	}
	if len(params.Audio) < 44 || string(params.Audio[:4]) != "RIFF" {
		return nil, errors.New("the recording is not a WAV file")
	}
	settings := r.voiceConfig()
	client, id, smart, err := r.transcriber(ctx, settings.Model)
	if err != nil {
		return nil, err
	}
	// What a person listed comes first, as a model may not take all.
	terms, known := append([]model.Term{}, settings.Terms...), map[string]bool{}
	for _, term := range terms {
		known[strings.ToLower(term.Text)] = true
	}
	for _, term := range params.Terms {
		if !known[strings.ToLower(term.Text)] {
			terms = append(terms, term)
		}
	}
	request := model.TranscriptionRequest{Model: id, Audio: params.Audio, Language: settings.Language, Terms: terms, Smart: smart && settings.Smart}
	if request.Smart {
		request.SourceText = params.SourceText
	}
	text, err := client.Transcribe(ctx, request)
	if err != nil {
		return nil, err
	}
	return map[string]any{"text": text}, nil
}

const (
	voiceTexts    = 40
	voiceDocument = 64 << 10
)

// voiceTerms collects the vocabulary of a session: what was said in it, and
// what its folder is about. The node that hears the speech may be another one.
func (r *Runtime) voiceTerms(ctx context.Context, raw json.RawMessage) (any, error) {
	var params struct {
		SessionID string `json:"session_id"`
		LocalPath string `json:"local_path"`
		// Text is what the composer holds already.
		Text string `json:"text"`
	}
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
	}
	sources, names, folder := []voice.Source{}, []string{"PiNest"}, params.LocalPath
	if params.SessionID != "" {
		// From the store: the running turn changes the session in memory.
		session, err := r.sessions.Load(params.SessionID)
		if err != nil {
			return nil, err
		}
		folder = session.Cwd
		said := []string{}
		for _, message := range session.Messages[max(0, len(session.Messages)-4*voiceTexts):] {
			if message.Role != model.RoleUser && message.Role != model.RoleAssistant {
				continue
			}
			for _, content := range message.Content {
				if content.Type == model.ContentText && content.Text != "" {
					said = append(said, content.Text)
				}
			}
		}
		said = said[max(0, len(said)-voiceTexts):]
		for index, text := range said {
			// What was said ten texts ago counts half.
			sources = append(sources, voice.Source{Text: text, Weight: 10 / float64(10+len(said)-1-index)})
		}
	}
	files := []string{}
	if folder != "" {
		for _, name := range []string{"README.md", "AGENTS.md"} {
			sources = append(sources, voice.Source{Text: beginning(filepath.Join(folder, name)), Weight: 0.1})
		}
		files = trackedFiles(ctx, folder)
		if len(files) > 0 {
			names = append(names, filepath.Base(folder))
		}
	}
	for _, skill := range r.projectSkills(folder) {
		names = append(names, skill.Name)
	}
	sources = append(sources, voice.Source{Text: params.Text, Weight: 1})
	return map[string]any{"terms": voice.Terms(sources, names, files)}, nil
}

func beginning(path string) string {
	file, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer file.Close()
	data, _ := io.ReadAll(io.LimitReader(file, voiceDocument))
	return strings.ToValidUTF8(string(data), "")
}

// trackedFiles is empty for a folder that is not under Git.
func trackedFiles(ctx context.Context, folder string) []string {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, "git", "-C", folder, "ls-files", "-z").Output()
	if err != nil {
		return nil
	}
	return strings.FieldsFunc(string(output), func(r rune) bool { return r == 0 })
}
