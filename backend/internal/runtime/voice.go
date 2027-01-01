package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/minetake01/pod-harness/backend/internal/domain"
	"github.com/minetake01/pod-harness/backend/internal/model"
	"github.com/minetake01/pod-harness/backend/internal/modelhost"
	"github.com/minetake01/pod-harness/backend/internal/voice"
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
	r.voice = voice.Open(filepath.Join(r.config.StateDir, "voice"), func(line string) { r.logger("[voice] " + line) })
	r.voice.Installed = func(id string) {
		// Who downloads a first model wants to use it.
		if r.voiceConfig().Model != "" {
			return
		}
		if err := r.changeVoice(func(settings *voiceSettings) { settings.Model = localVoice + "/" + id }); err != nil {
			r.logger(fmt.Sprintf("[voice] %v", err))
		}
	}
	r.voice.CheckSoon()
}

// hearing is a model that can turn speech into text now.
type hearing struct {
	// local is its id among the models of this PC; empty for one of a provider.
	local     string
	reference model.Reference
	smart     bool
}

func (r *Runtime) hearing(value string) (hearing, error) {
	if id, ok := strings.CutPrefix(value, localVoice+"/"); ok {
		return hearing{local: id}, r.voice.Usable(id)
	}
	reference, err := model.ParseReference(value)
	if err != nil {
		return hearing{}, err
	}
	how, err := r.models.Transcription(reference)
	return hearing{reference: reference, smart: how.Smart}, err
}

// hear returns also the call that a provider may charge.
func (r *Runtime) hear(ctx context.Context, with hearing, request model.TranscriptionRequest) (string, *domain.SideUsagePayload, error) {
	if with.local != "" {
		request.Model = with.local
		text, err := r.voice.Transcribe(ctx, request)
		return text, nil, err
	}
	text, call, err := r.models.Transcribe(ctx, with.reference, request)
	if err != nil {
		return "", nil, err
	}
	return text, sideUsage(domain.SideSpeech, call), nil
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
	case "nodes.voice":
		return view(nil)
	case "nodes.voice_save":
		return view(r.saveVoice(raw))
	case "nodes.voice_install":
		if err = decodeParams(raw, &params); err == nil {
			err = r.voice.Install(params.Model)
		}
		return view(err)
	case "nodes.voice_cancel":
		r.voice.Cancel()
		return view(nil)
	case "nodes.voice_check_update":
		return view(r.voice.Check(ctx))
	case "nodes.voice_remove":
		if err = decodeParams(raw, &params); err == nil {
			err = r.voice.Remove(params.Model)
		}
		if err == nil && r.voiceConfig().Model == localVoice+"/"+params.Model {
			err = r.changeVoice(func(settings *voiceSettings) { settings.Model = "" })
		}
		return view(err)
	case "nodes.voice_prepare":
		result, err := r.prepareVoice()
		return result, true, err
	case "nodes.voice_terms":
		result, err := r.voiceTerms(ctx, raw)
		return result, true, err
	case "nodes.voice_transcribe":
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

func (r *Runtime) saveVoice(raw json.RawMessage) error {
	var next voiceSettings
	if err := decodeParams(raw, &next); err != nil {
		return err
	}
	if next.Model != "" {
		if _, err := r.hearing(next.Model); err != nil {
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
func (r *Runtime) prepareVoice() (any, error) {
	settings := r.voiceConfig()
	if settings.Model == "" {
		return map[string]any{"ready": false, "edits": false}, nil
	}
	with, err := r.hearing(settings.Model)
	if err != nil {
		return nil, err
	}
	if with.local != "" {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
			defer cancel()
			if err := r.voice.Prepare(ctx, with.local); err != nil {
				// The transcription meets the same failure and reports it.
				r.logger(fmt.Sprintf("[voice] prepare: %v", err))
			}
		}()
	}
	return map[string]any{"ready": true, "edits": with.smart && settings.Smart}, nil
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
		return nil, errors.New("録音が WAV 形式ではありません")
	}
	settings := r.voiceConfig()
	with, err := r.hearing(settings.Model)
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
	request := model.TranscriptionRequest{Audio: params.Audio, Language: settings.Language, Terms: terms, Smart: with.smart && settings.Smart}
	if request.Smart {
		request.SourceText = params.SourceText
	}
	text, call, err := r.hear(ctx, with, request)
	if err != nil {
		return nil, err
	}
	return map[string]any{"text": text, "call": call}, nil
}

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
	place := voice.Place{Folder: params.LocalPath, Draft: params.Text, Names: []string{"Pod Harness"}}
	if params.SessionID != "" {
		// From the store: the running turn changes the session in memory.
		session, err := r.sessions.Load(params.SessionID)
		if err != nil {
			return nil, err
		}
		place.Folder, place.Said = session.Cwd, session.Said()
	}
	for _, skill := range r.skillsIn(place.Folder) {
		place.Names = append(place.Names, skill.Name)
	}
	return map[string]any{"terms": voice.Terms(place.Read(ctx))}, nil
}
