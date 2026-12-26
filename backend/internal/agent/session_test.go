package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/minetake01/pi-nest/backend/internal/model"
	"github.com/minetake01/pi-nest/backend/internal/packed"
)

func TestASessionGrowsByAppendingToItsJournal(t *testing.T) {
	store, err := OpenSessionStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	session := NewSession("s1", "node", t.TempDir(), nil, testModel)
	if err := store.Save(session); err != nil {
		t.Fatal(err)
	}
	session.Messages = append(session.Messages, say("one"))
	if err := store.Save(session); err != nil {
		t.Fatal(err)
	}
	session.Messages = append(session.Messages, say("two"))
	if err := store.Save(session); err != nil {
		t.Fatal(err)
	}
	journal, err := os.ReadFile(filepath.Join(store.root, "s1.messages.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if lines := strings.Count(string(journal), "\n"); lines != 2 {
		t.Fatalf("the journal holds %d lines, want 2: the session was rewritten whole", lines)
	}
	read, err := store.Load("s1")
	if err != nil {
		t.Fatal(err)
	}
	if len(read.Messages) != 2 || read.Messages[1].Content[0].Text != "two" {
		t.Fatalf("read back %d messages", len(read.Messages))
	}
}

func TestALegacySessionIsReadIntoTheJournal(t *testing.T) {
	root := t.TempDir()
	store, err := OpenSessionStore(root)
	if err != nil {
		t.Fatal(err)
	}
	legacy := NewSession("s2", "node", root, nil, testModel)
	legacy.Messages = []model.Message{say("kept one"), say("kept two")}
	data, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	packedData, err := packed.PackFast(data)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "s2.json.gz"), packedData, 0o600); err != nil {
		t.Fatal(err)
	}
	read, err := store.Load("s2")
	if err != nil {
		t.Fatal(err)
	}
	if len(read.Messages) != 2 || read.Messages[0].Content[0].Text != "kept one" {
		t.Fatalf("read back %d messages", len(read.Messages))
	}
	if _, err := os.Stat(filepath.Join(root, "s2.json.gz")); !os.IsNotExist(err) {
		t.Fatal("the old form is still there after the read")
	}
	if err := store.Save(read); err != nil {
		t.Fatal(err)
	}
	// The history keeps growing from where the old form ended, not from zero.
	read.Messages = append(read.Messages, say("kept three"))
	if err := store.Save(read); err != nil {
		t.Fatal(err)
	}
	again, err := store.Load("s2")
	if err != nil {
		t.Fatal(err)
	}
	if len(again.Messages) != 3 {
		t.Fatalf("read back %d messages after the next save", len(again.Messages))
	}
}

func TestATornTailIsDroppedAndWrittenAgain(t *testing.T) {
	root := t.TempDir()
	store, err := OpenSessionStore(root)
	if err != nil {
		t.Fatal(err)
	}
	session := NewSession("s3", "node", root, nil, testModel)
	session.Messages = append(session.Messages, say("whole"))
	if err := store.Save(session); err != nil {
		t.Fatal(err)
	}
	journal, err := os.OpenFile(filepath.Join(root, "s3.messages.jsonl"), os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	journal.WriteString(`{"role":"user","cont`) // the node died writing this one
	journal.Close()
	read, err := store.Load("s3")
	if err != nil {
		t.Fatal(err)
	}
	if len(read.Messages) != 1 {
		t.Fatalf("the torn line came back as %d messages", len(read.Messages))
	}
	read.Messages = append(read.Messages, say("next"))
	if err := store.Save(read); err != nil {
		t.Fatal(err)
	}
	again, err := store.Load("s3")
	if err != nil {
		t.Fatal(err)
	}
	if len(again.Messages) != 2 || again.Messages[1].Content[0].Text != "next" {
		t.Fatalf("read back %d messages after the next save", len(again.Messages))
	}
}

func TestARestartedSessionAnswersItsOpenCalls(t *testing.T) {
	client := &scriptedClient{responses: []model.Response{textResponse(testModel, "done")}}
	agent, sessions, _ := newTestAgent(t, client, &recordingSink{})
	session := NewSession("s4", "node", t.TempDir(), nil, testModel)
	session.Messages = append(session.Messages, say("go"), toolCallMessage("read", `{"path":"a.txt"}`))
	if err := sessions.Save(session); err != nil {
		t.Fatal(err)
	}
	loaded, err := sessions.Load("s4")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := agent.RunTurn(context.Background(), loaded, say("continue")); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, message := range client.requests[0].Messages {
		for _, part := range message.Content {
			if part.ToolResult != nil && strings.Contains(part.ToolResult.Text, "outcome is unknown") {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("the model saw no answer for the call the stopped node left open")
	}
}
