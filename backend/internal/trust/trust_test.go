package trust

import (
	"encoding/json"
	"strings"
	"testing"
)

type team struct {
	*testing.T
	hub, gui, node *Key
	codes          []string
	registry       *Registry
}

func newKey(t *testing.T) *Key {
	t.Helper()
	key, err := OpenKey(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func nodeDevice(key *Key, name string) Device {
	return Device{Key: key.ID(), Role: RoleNode, Name: name, SealKey: key.SealID()}
}

func newTeam(t *testing.T) *team {
	t.Helper()
	team := &team{T: t, hub: newKey(t), gui: newKey(t), node: newKey(t)}
	codes, set, err := NewCodes(team.hub.ID(), team.gui.ID())
	if err != nil {
		t.Fatal(err)
	}
	team.codes = codes
	first, err := Found(team.gui, "PC-1", team.hub.ID(), set)
	if err != nil {
		t.Fatal(err)
	}
	if team.registry, err = ReadLog([]Signed{first}); err != nil {
		t.Fatal(err)
	}
	team.must(team.registry.SignAdd(team.gui, nodeDevice(team.node, "PC-1")))
	return team
}

func (t *team) must(signed Signed, err error) {
	t.Helper()
	if err == nil {
		var next *Registry
		if next, err = t.registry.Append(signed); err == nil {
			t.registry = next
			return
		}
	}
	t.Fatal(err)
}

func (t *team) refused(what string, signed Signed, err error) {
	t.Helper()
	if err != nil {
		return
	}
	if _, err := t.registry.Append(signed); err == nil {
		t.Errorf("accepted %s", what)
	}
}

func TestOnlyARegisteredGUIChangesWhoBelongs(t *testing.T) {
	team := newTeam(t)
	stranger, second := newKey(t), newKey(t)
	gui := Device{Key: second.ID(), Role: RoleGUI, Name: "PC-2"}

	for name, key := range map[string]*Key{"the Hub": team.hub, "a node": team.node, "a stranger": stranger} {
		signed, err := team.registry.SignAdd(key, gui)
		team.refused("a GUI added by "+name, signed, err)
	}
	signed, err := team.registry.SignAdd(team.gui, nodeDevice(stranger, "PC-1"))
	team.refused("a second node of the same name", signed, err)
	signed, err = team.registry.SignRevoke(team.gui, []string{team.gui.ID()})
	team.refused("revoking the last GUI", signed, err)

	stale, err := team.registry.SignRevoke(team.gui, []string{team.node.ID()})
	if err != nil {
		t.Fatal(err)
	}
	team.must(team.registry.SignAdd(team.gui, gui))
	team.refused("an entry made for an earlier state", stale, nil)

	team.must(team.registry.SignRevoke(second, []string{team.gui.ID()}))
	signed, err = team.registry.SignAdd(team.gui, nodeDevice(stranger, "PC-3"))
	team.refused("a change by a revoked GUI", signed, err)
	signed, err = team.registry.SignAdd(second, Device{Key: team.gui.ID(), Role: RoleGUI, Name: "PC-1"})
	team.refused("the return of a revoked key", signed, err)
}

func TestABackupCodeAddsOneGUIAtItsOwnHubOnly(t *testing.T) {
	team := newTeam(t)
	fresh := newKey(t)
	gui := Device{Key: fresh.ID(), Role: RoleGUI, Name: "PC-9"}
	recovery, err := NewRecovery(strings.ToLower(" "+team.codes[3]), team.registry.CodeSalt())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := recovery.SignAdd(team.registry, newKey(t).ID(), gui); err == nil {
		t.Error("the code was used at a Hub it does not know")
	}
	signed, err := recovery.SignAdd(team.registry, team.hub.ID(), nodeDevice(fresh, "PC-9"))
	team.refused("a node added by a code", signed, err)

	team.must(recovery.SignAdd(team.registry, team.hub.ID(), gui))
	if !team.registry.IsGUI(fresh.ID()) || team.registry.UnusedCodes() != CodeCount-1 {
		t.Fatalf("members = %+v, codes left = %d", team.registry.Members(), team.registry.UnusedCodes())
	}
	again := newKey(t)
	if _, err := recovery.SignAdd(team.registry, team.hub.ID(), Device{Key: again.ID(), Role: RoleGUI, Name: "PC-8"}); err == nil {
		t.Error("a code worked twice")
	}

	_, set, err := NewCodes(team.hub.ID(), team.gui.ID())
	if err != nil {
		t.Fatal(err)
	}
	team.must(team.registry.SignCodes(fresh, set))
	if old, _ := NewRecovery(team.codes[4], team.registry.CodeSalt()); team.registry.HasUnusedCode(old.ID()) {
		t.Error("an old code outlived the new set")
	}

	// The Hub knows the codes' public side and could found a log around it.
	attacker := newKey(t)
	for name, hub := range map[string]string{"the same Hub": team.hub.ID(), "another Hub": newKey(t).ID()} {
		forged, _ := Found(attacker, "PC-1", hub, set)
		if _, err := ReadLog([]Signed{forged}); err == nil {
			t.Errorf("a forged log at %s took the codes over", name)
		}
	}
}

func TestANodeCarriesOutAnInstructionOnceAndOnlyItsOwn(t *testing.T) {
	team := newTeam(t)
	inbox := NewInbox(team.node)
	node, _ := team.registry.Node("PC-1")
	secret := json.RawMessage(`{"api_key":"sk-secret"}`)

	signed, err := team.gui.SignInstruction(team.registry, node, inbox.Run(), "agent.node_set_provider", secret, true)
	if err != nil {
		t.Fatal(err)
	}
	if text, _ := json.Marshal(signed); strings.Contains(string(text), "sk-secret") {
		t.Fatal("the Hub can read a sealed value")
	}
	method, params, err := inbox.Accept(team.registry, signed)
	if err != nil || method != "agent.node_set_provider" || string(params) != string(secret) {
		t.Fatalf("Accept = %q %s %v", method, params, err)
	}
	if _, _, err := inbox.Accept(team.registry, signed); err == nil {
		t.Error("a repeated instruction was accepted")
	}

	fresh := func() Signed {
		signed, err := team.gui.SignInstruction(team.registry, node, inbox.Run(), "agent.session_cancel", json.RawMessage(`{}`), false)
		if err != nil {
			t.Fatal(err)
		}
		return signed
	}
	altered := fresh()
	altered.Payload = strings.Replace(altered.Payload, "session_cancel", "session_prompt", 1)
	if _, _, err := inbox.Accept(team.registry, altered); err == nil {
		t.Error("an altered instruction was accepted")
	}
	if _, _, err := NewInbox(team.node).Accept(team.registry, fresh()); err == nil {
		t.Error("an instruction outlived the run it was for")
	}
	if _, _, err := NewInbox(newKey(t)).Accept(team.registry, fresh()); err == nil {
		t.Error("another node accepted the instruction")
	}
	forged, _ := team.hub.SignInstruction(team.registry, node, inbox.Run(), "agent.session_cancel", json.RawMessage(`{}`), false)
	if _, _, err := inbox.Accept(team.registry, forged); err != ErrBehind {
		t.Errorf("the Hub's own instruction: %v", err)
	}
}

func TestANodeNoticesThatItMissedAChange(t *testing.T) {
	team := newTeam(t)
	inbox, old := NewInbox(team.node), team.registry
	other := newKey(t)
	team.must(team.registry.SignAdd(team.gui, Device{Key: other.ID(), Role: RoleGUI, Name: "PC-2"}))
	node, _ := team.registry.Node("PC-1")
	signed, err := team.gui.SignInstruction(team.registry, node, inbox.Run(), "agent.node_models", nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := inbox.Accept(old, signed); err != ErrBehind {
		t.Fatalf("Accept = %v", err)
	}
	if _, _, err := inbox.Accept(team.registry, signed); err != nil {
		t.Fatal(err)
	}
}

func TestAnAnswerComesFromTheNodeThatWasAsked(t *testing.T) {
	team := newTeam(t)
	node, _ := team.registry.Node("PC-1")
	ask := func() Signed {
		signed, _ := team.gui.SignInstruction(team.registry, node, "run", "agent.node_models", nil, false)
		return signed
	}
	first, second := ask(), ask()
	answer, err := team.node.SignAnswer(first, "ok", nil)
	if err != nil {
		t.Fatal(err)
	}
	if result, err := OpenAnswer(node, first, answer); err != nil || string(result) != `"ok"` {
		t.Fatalf("OpenAnswer = %s %v", result, err)
	}
	if _, err := OpenAnswer(node, second, answer); err == nil {
		t.Error("the answer to another instruction was accepted")
	}
	forged, _ := team.hub.SignAnswer(first, "ok", nil)
	if _, err := OpenAnswer(node, first, forged); err == nil {
		t.Error("the Hub answered for the node")
	}
}

func TestAKnownLogIsNeitherShortenedNorReplaced(t *testing.T) {
	team, dir := newTeam(t), t.TempDir()
	store, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Pin("https://hub", team.registry); err != nil {
		t.Fatal(err)
	}
	older := team.registry.Log()[:1]
	team.must(team.registry.SignRevoke(team.gui, []string{team.node.ID()}))
	if changed, err := store.Follow(team.registry.Log()); err != nil || !changed {
		t.Fatalf("Follow = %v %v", changed, err)
	}
	if store, err = OpenStore(dir); err != nil {
		t.Fatal(err)
	}
	for name, log := range map[string][]Signed{"an older log": older, "another log": append(newTeam(t).registry.Log(), older...)} {
		if _, err := store.Follow(log); err == nil {
			t.Errorf("followed %s", name)
		}
	}
	if _, ok := store.Registry().Active(team.node.ID()); ok {
		t.Error("the revocation was forgotten")
	}
}
