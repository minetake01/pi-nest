package agent

import (
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func exists(t *testing.T, path string) bool {
	t.Helper()
	_, err := os.Stat(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return err == nil
}

func texts(t *testing.T, store *SessionStore, id string) string {
	t.Helper()
	session, err := store.Load(id)
	if err != nil {
		t.Fatal(err)
	}
	said := []string{}
	for _, message := range session.Messages {
		said = append(said, message.Content[0].Text)
	}
	return strings.Join(said, " ")
}

// packedSession is a session of two messages, whose journal is packed.
func packedSession(t *testing.T, root string) (*SessionStore, *Session) {
	t.Helper()
	store := openTestStore(t, root)
	session := NewSession("s", "node", root, nil, testModel)
	session.Messages = append(session.Messages, say("one"), say("two"))
	if err := store.Save(session); err != nil {
		t.Fatal(err)
	}
	if err := store.Pack("s"); err != nil {
		t.Fatal(err)
	}
	if exists(t, store.journalPath("s")) || !exists(t, store.packedPath("s")) {
		t.Fatal("the journal was not packed")
	}
	return store, session
}

func TestOnlySessionsThatRestAreListed(t *testing.T) {
	root := t.TempDir()
	store := openTestStore(t, root)
	for _, id := range []string{"old", "new", "packed"} {
		session := NewSession(id, "node", root, nil, testModel)
		session.Messages = append(session.Messages, say("hi"))
		if err := store.Save(session); err != nil {
			t.Fatal(err)
		}
	}
	past := time.Now().Add(-48 * time.Hour)
	for _, id := range []string{"old", "packed"} {
		if err := os.Chtimes(store.journalPath(id), past, past); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.Pack("packed"); err != nil {
		t.Fatal(err)
	}
	ids, err := store.Resting(time.Now().Add(-24 * time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(ids, []string{"old"}) {
		t.Fatalf("resting = %v", ids)
	}
}

func TestAPackedSessionIsReadAsItIsAndGoesOn(t *testing.T) {
	root := t.TempDir()
	store, session := packedSession(t, root)
	if got := texts(t, store, "s"); got != "one two" {
		t.Fatalf("read back %q", got)
	}
	// Neither reading it nor saving its state unpacks it.
	if err := store.Save(session); err != nil {
		t.Fatal(err)
	}
	if exists(t, store.journalPath("s")) {
		t.Fatal("the session was unpacked although nothing was added")
	}
	session.Messages = append(session.Messages, say("three"))
	if err := store.Save(session); err != nil {
		t.Fatal(err)
	}
	if !exists(t, store.journalPath("s")) || exists(t, store.packedPath("s")) {
		t.Fatal("the session that goes on is still packed")
	}
	if got := texts(t, openTestStore(t, root), "s"); got != "one two three" {
		t.Fatalf("read back %q", got)
	}
}

func TestAStoreThatDidNotReadAPackedSessionAddsToIt(t *testing.T) {
	root := t.TempDir()
	_, session := packedSession(t, root)
	store := openTestStore(t, root)
	session.Messages = append(session.Messages, say("three"))
	if err := store.Save(session); err != nil {
		t.Fatal(err)
	}
	if got := texts(t, store, "s"); got != "one two three" {
		t.Fatalf("read back %q", got)
	}
}

func TestTheJournalCountsWhileBothFilesAreThere(t *testing.T) {
	root := t.TempDir()
	store, session := packedSession(t, root)
	stale, err := os.ReadFile(store.packedPath("s"))
	if err != nil {
		t.Fatal(err)
	}
	session.Messages = append(session.Messages, say("three"))
	if err := store.Save(session); err != nil {
		t.Fatal(err)
	}
	// The node stopped before it removed the packed file.
	if err := os.WriteFile(store.packedPath("s"), stale, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := texts(t, store, "s"); got != "one two three" {
		t.Fatalf("read back %q", got)
	}
	if err := store.Pack("s"); err != nil {
		t.Fatal(err)
	}
	if got := texts(t, store, "s"); got != "one two three" {
		t.Fatalf("read back %q after packing again", got)
	}
}

func TestADamagedPackedSessionIsAnErrorAndIsKept(t *testing.T) {
	root := t.TempDir()
	store, session := packedSession(t, root)
	if err := os.WriteFile(store.packedPath("s"), []byte("damaged"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Load("s"); err == nil {
		t.Fatal("a damaged session was read as if it were empty")
	}
	session.Messages = append(session.Messages, say("three"))
	if err := store.Save(session); err == nil {
		t.Fatal("a message was added to a damaged session")
	}
	if !exists(t, store.packedPath("s")) || exists(t, store.journalPath("s")) {
		t.Fatal("the damaged file was replaced")
	}
}

func TestRemovingAPackedSessionLeavesNothing(t *testing.T) {
	store, _ := packedSession(t, t.TempDir())
	if err := store.Remove("s"); err != nil {
		t.Fatal(err)
	}
	if exists(t, store.packedPath("s")) || exists(t, store.statePath("s")) {
		t.Fatal("a file of the removed session is still there")
	}
}
