package agent

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/minetake01/pod-harness/backend/internal/model"
	"github.com/minetake01/pod-harness/backend/internal/snapshot"
	"github.com/minetake01/pod-harness/backend/internal/tools"
)

func TestAnImageIsStoredOnceAndReferredToEverywhere(t *testing.T) {
	client := &scriptedClient{responses: []model.Response{toolCall("call-1"), textResponse(testModel, "done")}}
	sink := &recordingSink{}
	agent, sessions, snapshots := newTestAgentWith(t, client, sink, tools.NewRegistry(pictureTool{}), nil)
	attached := onePixel
	message := model.Message{Role: model.RoleUser, Content: []model.Content{
		model.ImageContent(model.Image{Name: "a.png", MIMEType: "image/png", Data: attached}),
	}}
	if _, err := agent.RunTurn(context.Background(), NewSession("s", "n", t.TempDir(), nil, testModel), message); err != nil {
		t.Fatal(err)
	}
	if last := client.requests[1].Messages; !bytes.Equal(last[0].Content[0].Image.Data, attached) || !bytes.Equal(last[2].Content[0].ToolResult.Images[0].Data, onePixel) {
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
	if !bytes.Equal(seen[EventUserMessage], attached) || !bytes.Equal(seen[EventToolResult], onePixel) {
		t.Fatalf("images in the log = %v", seen)
	}

	messages := recordedCalls(t, sessions, snapshots, "s")[1].Messages
	for _, image := range []model.Image{*messages[0].Content[0].Image, messages[2].Content[0].ToolResult.Images[0]} {
		if image.SHA256 == "" || len(image.Data) != 0 {
			t.Errorf("image in the recorded model call = %+v", image)
		}
	}
}

func TestABrokenAttachmentDoesNotEnterTheHistory(t *testing.T) {
	client := &scriptedClient{}
	agent, _, _ := newTestAgentWith(t, client, nil, tools.NewRegistry(), nil)
	session := NewSession("s", "n", t.TempDir(), nil, testModel)
	message := model.Message{Role: model.RoleUser, Content: []model.Content{
		model.ImageContent(model.Image{Name: "a.png", MIMEType: "image/png", Data: onePixel[:len(onePixel)-20]}),
	}}
	if _, err := agent.RunTurn(context.Background(), session, message); err == nil || !strings.Contains(err.Error(), "a.png") {
		t.Fatalf("err = %v", err)
	}
	if len(session.Messages) != 0 || session.Turn != 0 || len(client.requests) != 0 {
		t.Fatalf("session = %+v", session)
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
