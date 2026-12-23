package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/minetake01/pi-nest/backend/internal/model"
	"github.com/minetake01/pi-nest/backend/internal/snapshot"
	"github.com/minetake01/pi-nest/backend/internal/tools"
)

func TestAnImageIsStoredOnceAndReferredToEverywhere(t *testing.T) {
	client := &scriptedClient{responses: []model.Response{toolCall("call-1"), textResponse(testModel, "done")}}
	sink := &recordingSink{}
	agent, sessions, snapshots := newTestAgentWith(t, client, sink, tools.NewRegistry(pictureTool{}), nil)
	attached := []byte("attached bytes")
	message := model.Message{Role: model.RoleUser, Content: []model.Content{
		model.ImageContent(model.Image{Name: "a.png", MIMEType: "image/png", Data: attached}),
	}}
	if _, err := agent.RunTurn(context.Background(), NewSession("s", "n", t.TempDir(), nil, testModel), message); err != nil {
		t.Fatal(err)
	}
	if last := client.requests[1].Messages; !bytes.Equal(last[0].Content[0].Image.Data, attached) || len(last[2].Content[0].ToolResult.Images[0].Data) != 1 {
		t.Fatal("the model did not get the image itself")
	}

	seen := map[EventKind][]byte{}
	for _, event := range sink.events {
		for _, image := range event.Images {
			data, err := snapshots.Get(snapshot.Digest(image.SHA256))
			if err != nil {
				t.Fatal(err)
			}
			seen[event.Kind] = data
		}
	}
	if !bytes.Equal(seen[EventUserMessage], attached) || !bytes.Equal(seen[EventToolResult], []byte{1}) {
		t.Fatalf("images in the log = %v", seen)
	}

	records, err := sessions.ReadSnapshots("s")
	if err != nil {
		t.Fatal(err)
	}
	data, err := snapshots.Get(records[2].Digest)
	if err != nil {
		t.Fatal(err)
	}
	var request model.Request
	if err := json.Unmarshal(data, &request); err != nil {
		t.Fatal(err)
	}
	for _, image := range []model.Image{*request.Messages[0].Content[0].Image, request.Messages[2].Content[0].ToolResult.Images[0]} {
		if image.SHA256 == "" || len(image.Data) != 0 {
			t.Errorf("image in the recorded model call = %+v", image)
		}
	}
}

func TestAnAnswerKeepsTheImagesItShows(t *testing.T) {
	cwd := t.TempDir()
	for _, name := range []string{"a.png", "b c.png", "code.png", "html.png"} {
		if err := os.WriteFile(filepath.Join(cwd, name), []byte("\x89PNG\r\n\x1a\n"+name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	answer := strings.Join([]string{
		"![one](a.png) ![again](a.png) `![no](code.png)` ![two](<b c.png>)",
		"<div>![in html](html.png)</div>",
		"![gone](missing.png) ![web](https://example.com/a.png)",
		"```", "![no](code.png)", "```",
	}, "\n")
	names := []string{}
	for _, image := range shownImages(answer, cwd) {
		names = append(names, image.Name)
	}
	if got := strings.Join(names, "|"); got != "a.png|b c.png|html.png" {
		t.Fatalf("shown = %s", got)
	}
}
