package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"testing"

	"github.com/minetake01/pod-harness/backend/internal/model"
	"github.com/minetake01/pod-harness/backend/internal/sessionmonitor"
)

func TestANodeRemembersAfterARestartWhichMemoriesASessionKnows(t *testing.T) {
	rt := newNode(t, "")
	var created struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal([]byte(mustRequest(t, rt, "sessions.create", `{}`)), &created); err != nil {
		t.Fatal(err)
	}
	session, err := rt.live.Get(created.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rt.live.Turn(session, func(context.Context) (model.StopReason, error) {
		_, err := session.Deliver(sessionmonitor.Delivery{
			Phase: sessionmonitor.PhaseInitial, ModelType: "decision", Model: "direct:openai/judge",
			Content: "Use tabs.", UnitIDs: []string{"u1"}, DurationMS: 12,
		})
		return model.StopEndTurn, err
	}); err != nil {
		t.Fatal(err)
	}
	stored := session.Owned()
	stored.Messages = append(stored.Messages, model.Message{Role: model.RoleTool, Content: []model.Content{
		model.ToolResultContent(model.ToolResult{ToolCallID: "c1", Name: "memory_search", Text: `{"units":[{"id":"u2"}]}`}),
	}})
	if err := rt.sessions.Save(stored); err != nil {
		t.Fatal(err)
	}
	again, err := rt.loadSession(created.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if known := again.KnownMemories(); !known["u1"] || !known["u2"] || len(known) != 2 {
		t.Fatalf("known after a restart = %v", known)
	}
}

func TestOnlyAModelThatLooksAtImagesMonitorsThem(t *testing.T) {
	rt := newNode(t, "")
	if err := rt.models.Change(func(settings *model.Settings) error {
		settings.ManualModels = append(settings.ManualModels, model.ManualModel{
			Backend: model.BackendDirect, Provider: model.ProviderOpenAICompatible, Model: "seeing", Name: "Seeing",
			Capabilities: model.Capabilities{Images: true},
		})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var small bytes.Buffer
	if err := png.Encode(&small, image.NewGray(image.Rect(0, 0, 30, 20))); err != nil {
		t.Fatal(err)
	}
	given := []model.Image{{Name: "broken.png", Data: []byte("no image")}, {Name: "a.png", Data: small.Bytes()}}
	for _, test := range []struct {
		monitor, model string
		images, width  int
	}{
		{"llm", "seeing", 1, 30}, {"decision", "seeing", 1, 512},
		{"llm", "gpt-test", 0, 0}, {"decision", "gpt-test", 0, 0},
		{"llm", "unheard-of", 0, 0}, {"decision", "unheard-of", 0, 0},
	} {
		reference := model.Reference{Backend: model.BackendDirect, Provider: model.ProviderOpenAICompatible, Model: test.model}
		images := rt.monitorImages(context.Background(), test.monitor, reference, given)
		if len(images) != test.images {
			t.Errorf("%s %s: %d image(s)", test.monitor, test.model, len(images))
			continue
		}
		for _, shown := range images {
			if size, err := png.DecodeConfig(bytes.NewReader(shown.Data)); err != nil || shown.Name != "a.png" || size.Width != test.width {
				t.Errorf("%s %s: %s is %d wide, %v", test.monitor, test.model, shown.Name, size.Width, err)
			}
		}
	}
}
