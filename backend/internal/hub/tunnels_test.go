package hub

import (
	"context"
	"io"
	"net"
	"testing"
	"time"
)

// tunnel has a GUI ask for node-a and that node come.
func (h *testHub) tunnel(node *peer) (gui, end net.Conn) {
	h.Helper()
	type outcome struct {
		conn net.Conn
		err  error
	}
	asked := make(chan outcome, 1)
	go func() {
		conn, err := h.client("ui").Tunnel(context.Background(), h.keys["node-a"].ID())
		asked <- outcome{conn, err}
	}()
	id := node.method("tunnel.open")["params"].(map[string]any)["id"].(string)
	if _, err := h.client("node-b").Attach(context.Background(), id); err == nil {
		h.Fatal("another node took the tunnel")
	}
	end, err := h.client("node-a").Attach(context.Background(), id)
	if err != nil {
		h.Fatal(err)
	}
	got := <-asked
	if got.err != nil {
		h.Fatal(got.err)
	}
	if _, err := h.client("node-a").Attach(context.Background(), id); err == nil {
		h.Fatal("the tunnel was taken twice")
	}
	return got.conn, end
}

func ends(t *testing.T, conn net.Conn) {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := conn.Read(make([]byte, 1)); err == nil {
		t.Fatal("the tunnel still carries something")
	} else if timeout, ok := err.(net.Error); ok && timeout.Timeout() {
		t.Fatal("the tunnel is still open")
	}
}

func TestATunnelCarriesBytesBothWaysAndEndsWithEitherSide(t *testing.T) {
	h := startHub(t)
	gui, node := h.tunnel(h.node("node-a"))
	for _, way := range [][2]net.Conn{{gui, node}, {node, gui}} {
		sent := make([]byte, 1<<20)
		for index := range sent {
			sent[index] = byte(index * 7)
		}
		go func() { _, _ = way[0].Write(sent) }()
		got := make([]byte, len(sent))
		if _, err := io.ReadFull(way[1], got); err != nil || string(got) != string(sent) {
			t.Fatalf("carried other bytes: %v", err)
		}
	}
	_ = gui.Close()
	ends(t, node)
}

func TestOnlyAGUIOpensATunnelAndOnlyToANodeThatIsThere(t *testing.T) {
	h := startHub(t)
	ctx := context.Background()
	if _, err := h.client("ui").Tunnel(ctx, h.keys["node-a"].ID()); err == nil {
		t.Fatal("a tunnel to a node that is away")
	}
	h.node("node-a")
	for name, node := range map[string]string{"node-b": "node-a", "stranger": "node-a", "ui": "stranger"} {
		if _, err := h.client(name).Tunnel(ctx, h.keys[node].ID()); err == nil {
			t.Errorf("%s got a tunnel to %s", name, node)
		}
	}
}

func TestARevokedDeviceLosesItsTunnels(t *testing.T) {
	h := startHub(t)
	gui, _ := h.tunnel(h.node("node-a"))
	entry, err := h.registry.SignRevoke(h.keys["ui"], []string{h.keys["node-a"].ID()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.client("ui").AddEntry(context.Background(), entry); err != nil {
		t.Fatal(err)
	}
	ends(t, gui)
}
