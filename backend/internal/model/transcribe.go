package model

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/openai/openai-go/v4"
	"github.com/openai/openai-go/v4/packages/param"
	"google.golang.org/genai"
)

// Term is a word a speaker is likely to say, spelled as it should be written.
// Reading is how it sounds, where the spelling does not tell.
type Term struct {
	Text    string `json:"text"`
	Reading string `json:"reading,omitempty"`
}

type TranscriptionRequest struct {
	Model string
	// Audio is a WAV file.
	Audio []byte
	// Language is an ISO 639-1 code; empty lets the model find out.
	Language string
	// Terms are the likely words, the most important first. A model gets as
	// many as it can use.
	Terms []Term
	// Smart asks for text that reads well instead of every word as spoken.
	Smart bool
	// SourceText is what the speech says how to change; the answer replaces it.
	SourceText string
}

// Transcriber turns speech into text. The usage is nil when the model did not
// say it in tokens.
type Transcriber interface {
	Transcribe(ctx context.Context, request TranscriptionRequest) (string, *Usage, error)
}

// Transcriber returns the client of a provider that turns speech into text, and
// how that provider does it.
func (f *Factory) Transcriber(ctx context.Context, reference Reference) (Transcriber, Transcription, error) {
	provider, ok := reference.provider()
	if !ok || provider.Transcription == nil {
		return nil, Transcription{}, fmt.Errorf("モデル %s は文字起こしに使えません", reference)
	}
	client, err := f.Client(ctx, reference)
	if err != nil {
		return nil, Transcription{}, err
	}
	return client.(Transcriber), *provider.Transcription, nil
}

const (
	googleTerms     = 1000
	googleSourceMax = 64 << 10
)

// googleLanguages are the locales Google wants for the languages a person can
// choose. Another code is passed on as it is.
var googleLanguages = map[string]string{
	"ja": "ja-JP", "en": "en-US", "zh": "cmn-Hans-CN", "ko": "ko-KR", "de": "de-DE",
	"fr": "fr-FR", "es": "es-419", "pt": "pt-BR", "it": "it-IT", "ru": "ru-RU",
}

func (g *Google) Transcribe(ctx context.Context, request TranscriptionRequest) (string, *Usage, error) {
	config := &genai.AudioTranscriptionConfig{Mode: genai.AudioTranscriptionConfigModeVerbatim}
	if request.Language != "" {
		code := request.Language
		if locale, ok := googleLanguages[code]; ok {
			code = locale
		}
		config.LanguageCodes = []string{code}
	}
	for _, term := range first(request.Terms, googleTerms) {
		config.CustomVocabulary = append(config.CustomVocabulary, term.Text)
	}
	if request.Smart {
		if len(request.SourceText) > googleSourceMax {
			return "", nil, errors.New("声で直せる文章は 64 KiB までです")
		}
		config.Mode = genai.AudioTranscriptionConfigModeSmart
		config.SourceText = request.SourceText
	}
	response, err := g.client.Models.GenerateContent(ctx, request.Model,
		[]*genai.Content{{Role: genai.RoleUser, Parts: []*genai.Part{{InlineData: &genai.Blob{MIMEType: "audio/wav", Data: request.Audio}}}}},
		&genai.GenerateContentConfig{
			AudioTranscriptionConfig: config,
			// The version the SDK calls by itself does not know that field.
			HTTPOptions: &genai.HTTPOptions{APIVersion: "v1beta"},
		})
	if err != nil {
		return "", nil, err
	}
	if len(response.Candidates) == 0 {
		return "", nil, errors.New("文字起こしが拒否されました")
	}
	candidate := response.Candidates[0]
	switch candidate.FinishReason {
	case "", genai.FinishReasonStop:
	default:
		// Part of a text must not pass for the whole.
		return "", nil, fmt.Errorf("文字起こしが途中で終わりました: %s", candidate.FinishReason)
	}
	text := ""
	if candidate.Content != nil {
		for _, part := range candidate.Content.Parts {
			if part == nil || part.Thought {
				continue
			}
			spoken := part.Text
			if part.AudioTranscription != nil && part.AudioTranscription.Text != "" {
				spoken = part.AudioTranscription.Text
			}
			text = joinSpoken(text, spoken)
		}
	}
	var used *Usage
	if response.UsageMetadata != nil {
		usage := usageFromGoogle(response.UsageMetadata)
		used = &usage
	}
	return strings.TrimSpace(text), used, nil
}

// joinSpoken puts a space between two parts, except where the script has none.
func joinSpoken(before, after string) string {
	last, _ := utf8.DecodeLastRuneInString(before)
	next, _ := utf8.DecodeRuneInString(after)
	if before == "" || after == "" || unicode.IsSpace(last) || unicode.IsSpace(next) || unspaced(last) || unspaced(next) {
		return before + after
	}
	return before + " " + after
}

func unspaced(r rune) bool {
	return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana) || (r >= 0x3000 && r <= 0x303f) || (r >= 0xff00 && r <= 0xffef)
}

// Transcribe speaks to the endpoint OpenAI made for it. What the models behind
// it take as context differs, and only the name tells them apart.
func (c *OpenAICompatible) Transcribe(ctx context.Context, request TranscriptionRequest) (string, *Usage, error) {
	params := openai.AudioTranscriptionNewParams{
		File:  openai.File(bytes.NewReader(request.Audio), "speech.wav", "audio/wav"),
		Model: openai.AudioModel(request.Model),
	}
	name := strings.ToLower(request.Model)
	if strings.Contains(name, "gpt-transcribe") {
		params.Keywords, params.Prompt = keywords(request.Terms)
		if request.Language != "" {
			params.Languages = []string{request.Language}
		}
	} else {
		if request.Language != "" {
			params.Language = openai.String(request.Language)
		}
		if prompt := spokenContext(name, request.Terms); prompt != "" {
			params.Prompt = openai.String(prompt)
		}
		// llama-server would otherwise pick words at random.
		params.Temperature = openai.Float(0)
	}
	response, err := c.client.Audio.Transcriptions.New(ctx, params)
	if err != nil {
		return "", nil, err
	}
	var used *Usage
	if usage := response.Usage; usage.Type == "tokens" {
		used = &Usage{InputTokens: int(usage.InputTokens), OutputTokens: int(usage.OutputTokens), TotalTokens: int(usage.TotalTokens)}
	}
	return strings.TrimSpace(response.Text), used, nil
}

// keywords are literal, and one the API does not like fails the whole request.
// The readings go into the free text beside them.
func keywords(terms []Term) ([]string, param.Opt[string]) {
	words, readings := []string{}, []string{}
	for _, term := range first(terms, 100) {
		if strings.ContainsAny(term.Text+term.Reading, "<>\r\n") {
			continue
		}
		words = append(words, term.Text)
		if term.Reading != "" && len(readings) < 30 {
			readings = append(readings, term.Text+"（"+term.Reading+"）")
		}
	}
	prompt := "Instructions dictated to a coding agent."
	if len(readings) > 0 {
		prompt += " " + strings.Join(readings, "、")
	}
	return words, openai.String(prompt)
}

// spokenContext writes the terms the way the model reads its context. Qwen3-ASR
// takes a system message: with the readings on a line of their own before the
// terms, more were spelled right than with each reading beside its term, and a
// bare list was once repeated instead of the speech.
// Whisper sees the end of what was said before, and only 224 tokens of it.
func spokenContext(model string, terms []Term) string {
	if len(terms) == 0 {
		return ""
	}
	if strings.Contains(model, "qwen3-asr") {
		words, readings := []string{}, []string{}
		for _, term := range first(terms, 80) {
			words = append(words, term.Text)
			if term.Reading != "" {
				readings = append(readings, term.Reading+"は"+term.Text)
			}
		}
		prompt := "用語: " + strings.Join(words, "、")
		if len(readings) > 0 {
			prompt = "読み: " + strings.Join(readings, "、") + "\n" + prompt
		}
		return prompt
	}
	words := []string{}
	for _, term := range first(terms, 30) {
		words = append(words, term.Text)
	}
	return strings.Join(words, ", ") + "."
}

func first(terms []Term, limit int) []Term { return terms[:min(limit, len(terms))] }
