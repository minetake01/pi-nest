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
	"github.com/minetake01/pi-nest/backend/internal/packed"
	"github.com/minetake01/pi-nest/backend/internal/snapshot"
	"github.com/minetake01/pi-nest/backend/internal/tools"
)

func openTestStore(t *testing.T, root string) *SessionStore {
	t.Helper()
	snapshots, err := snapshot.Open(filepath.Join(root, "snapshots"))
	if err != nil {
		t.Fatal(err)
	}
	store, err := OpenSessionStore(root, snapshots)
	if err != nil {
		t.Fatal(err)
	}
	return store
}

func TestOnlyTheWordsOfAConversationAreSaid(t *testing.T) {
	session := &Session{Messages: []model.Message{
		say("a question"),
		{Role: model.RoleAssistant, Content: []model.Content{{Type: model.ContentThinking, Thinking: "a thought"}, model.TextContent(""), model.TextContent("an answer")}},
		{Role: model.RoleTool, Content: []model.Content{model.TextContent("a result")}},
	}}
	if got := strings.Join(session.Said(), "|"); got != "a question|an answer" {
		t.Fatalf("said = %q", got)
	}
}

func TestASessionIDIsNoPath(t *testing.T) {
	store := openTestStore(t, t.TempDir())
	for _, id := range []string{"", " ", "a/b", `a\b`, "../a"} {
		if err := store.Save(NewSession(id, "node", "", nil, testModel)); err == nil {
			t.Errorf("a session was saved as %q", id)
		}
	}
}

func TestASessionGrowsByAppendingToItsJournal(t *testing.T) {
	store := openTestStore(t, t.TempDir())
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
	store := openTestStore(t, root)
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
	store := openTestStore(t, root)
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

func TestAMessageWithoutItsLineBreakIsWrittenAgain(t *testing.T) {
	root := t.TempDir()
	store := openTestStore(t, root)
	session := NewSession("s5", "node", root, nil, testModel)
	session.Messages = append(session.Messages, say("one"), say("two"))
	if err := store.Save(session); err != nil {
		t.Fatal(err)
	}
	path := store.journalPath("s5")
	whole, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(path, whole.Size()-1); err != nil {
		t.Fatal(err)
	}
	// The node starts again and saves without having read the session.
	store = openTestStore(t, root)
	session.Messages = append(session.Messages, say("three"))
	if err := store.Save(session); err != nil {
		t.Fatal(err)
	}
	read, err := store.Load("s5")
	if err != nil {
		t.Fatal(err)
	}
	if len(read.Messages) != 3 || read.Messages[1].Content[0].Text != "two" || read.Messages[2].Content[0].Text != "three" {
		t.Fatalf("read back %+v", read.Messages)
	}
}

func TestASaveDoesNotReadTheJournalAgain(t *testing.T) {
	store := openTestStore(t, t.TempDir())
	session := NewSession("s6", "node", t.TempDir(), nil, testModel)
	session.Messages = append(session.Messages, say("one"))
	if err := store.Save(session); err != nil {
		t.Fatal(err)
	}
	// Reading would drop this tail.
	if err := os.WriteFile(store.journalPath("s6"), []byte("unread"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := store.Save(session); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(store.journalPath("s6")); string(data) != "unread" {
		t.Fatalf("journal = %q", data)
	}
}

func TestTheJournalRefersToStoredImages(t *testing.T) {
	client := &scriptedClient{responses: []model.Response{
		toolCall("call-1"), textResponse(testModel, "done"), textResponse(testModel, "again"), textResponse(testModel, "blind"),
	}}
	agent, sessions, snapshots := newTestAgentWith(t, client, &recordingSink{}, tools.NewRegistry(pictureTool{}), nil)
	attached := bytes.Repeat([]byte("attached bytes"), 100)
	message := model.Message{Role: model.RoleUser, Content: []model.Content{
		model.ImageContent(model.Image{Name: "a.png", MIMEType: "image/png", Data: attached}),
	}}
	if _, err := agent.RunTurn(context.Background(), NewSession("s7", "n", t.TempDir(), nil, testModel), message); err != nil {
		t.Fatal(err)
	}
	journal, err := os.ReadFile(sessions.journalPath("s7"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(journal, []byte(`"data"`)) || !bytes.Contains(journal, []byte(snapshot.DigestOf(attached))) {
		t.Fatalf("journal = %s", journal)
	}

	next := func() []model.Message {
		loaded, err := sessions.Load("s7")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := agent.RunTurn(context.Background(), loaded, say("go on")); err != nil {
			t.Fatal(err)
		}
		return client.requests[len(client.requests)-1].Messages
	}
	seen := next()
	if !bytes.Equal(seen[0].Content[0].Image.Data, attached) || !bytes.Equal(seen[2].Content[0].ToolResult.Images[0].Data, []byte{1}) {
		t.Fatal("the model did not get the images of a session that was read back")
	}

	for _, data := range [][]byte{attached, {1}} {
		if err := snapshots.Remove(snapshot.DigestOf(data)); err != nil {
			t.Fatal(err)
		}
	}
	seen = next()
	result := seen[2].Content[0].ToolResult
	if !strings.Contains(seen[0].Content[0].Text, "missing") || len(result.Images) != 0 || !strings.Contains(result.Text, "missing") {
		t.Fatalf("lost images are shown as %+v and %+v", seen[0].Content[0], result)
	}
}

func TestAnImageThatIsNotStoredStaysInTheJournal(t *testing.T) {
	store := openTestStore(t, t.TempDir())
	session := NewSession("s8", "node", t.TempDir(), nil, testModel)
	data := []byte("only here")
	session.Messages = []model.Message{{Role: model.RoleUser, Content: []model.Content{
		model.ImageContent(model.Image{MIMEType: "image/png", Data: data, SHA256: snapshot.DigestOf(data).String()}),
	}}}
	if err := store.Save(session); err != nil {
		t.Fatal(err)
	}
	read, err := store.Load("s8")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(read.Messages[0].Content[0].Image.Data, data) {
		t.Fatal("the image is lost")
	}
}
