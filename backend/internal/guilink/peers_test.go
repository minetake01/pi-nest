package guilink_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/minetake01/pod-harness/backend/internal/trust"
)

// tellAddress gives a GUI the address of a node, as the Hub does for one that is
// reachable from other PCs. The nodes of these tests listen on this PC only.
func (g *gui) tellAddress(of *gui) {
	g.Helper()
	key, err := trust.OpenKey(of.nodeDir)
	if err != nil {
		g.Fatal(err)
	}
	url, err := trust.ReadEndpoint(of.nodeDir)
	if err != nil {
		g.Fatal(err)
	}
	known, _ := json.Marshal(map[string][]string{key.ID(): {"127.0.0.1:1", strings.TrimPrefix(url, "https://")}})
	if err := os.WriteFile(filepath.Join(g.dir, "node-addresses.json"), known, 0o600); err != nil {
		g.Fatal(err)
	}
}

func TestAnotherPCIsUsedDirectlyAndWithoutTheHub(t *testing.T) {
	w := newWorld(t)
	first, codes := w.founder()
	first.node()
	first.useModel(answering(t))
	session, _ := first.session(map[string]any{})
	first.sayOK(session, "one")
	other := w.second(codes[0])
	other.Close()

	again := other.again()
	again.tellAddress(first)
	again = again.again()
	again.connect(w)
	eventually(t, "the direct connection", func() bool { return again.way("PC-1") == "direct" })
	w.stop()
	again.sayOK(session, "two")
	if said := again.recorded(session, "assistant_message"); len(said) != 2 || said[1] != "re: two" {
		t.Fatalf("answers = %q", said)
	}
	again.Close()

	// It also finds the node when the Hub is away from the start.
	late := again.again()
	var state struct {
		State  string
		Online bool
	}
	late.do("connect", map[string]any{"url": w.url}, &state)
	if state.State != "connected" || state.Online {
		t.Fatalf("state = %+v", state)
	}
	eventually(t, "the node", func() bool { return late.way("PC-1") == "direct" })
	late.sayOK(session, "three")
}

func TestATunnelComesBackWithTheHub(t *testing.T) {
	w := newWorld(t)
	first, codes := w.founder()
	first.node()
	first.useModel(answering(t))
	session, _ := first.session(map[string]any{})
	other := w.second(codes[0])
	other.sayOK(session, "one")
	w.stop()
	eventually(t, "the end of the tunnel", func() bool { return other.way("PC-1") == "" })
	first.sayOK(session, "two")
	w.start()
	var state struct{ State string }
	eventually(t, "the Hub", func() bool {
		return other.try("connect", map[string]any{"url": w.url}, &state) == nil && state.State == "connected"
	})
	eventually(t, "the tunnel", func() bool { return other.way("PC-1") == "tunnel" })
	if said := other.recorded(session, "user_message"); strings.Join(said, ",") != "one,two" {
		t.Fatalf("said = %q", said)
	}
	other.sayOK(session, "three")
}
