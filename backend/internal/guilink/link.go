// Package guilink is the GUI's side of Pod Harness's trust: it holds the GUI's key,
// signs what the person does, and checks what comes back before it is shown. The
// desktop shell runs it as a child and speaks JSON lines with it.
package guilink

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"

	"github.com/minetake01/pod-harness/backend/internal/hubclient"
	"github.com/minetake01/pod-harness/backend/internal/trust"
)

type Options struct {
	// Dir holds this GUI's key and device log, NodeDir those of the node on
	// this PC.
	Dir, NodeDir string
	// Name is this PC's name, NodeName the one its node registers with.
	Name, NodeName string
}

type Link struct {
	Options
	store *trust.Store
	emit  func(event string, payload any)

	// life ends with Close.
	life context.Context
	end  context.CancelFunc

	mu  sync.Mutex
	key *trust.Key
	// session is the connection to the Hub.
	session *session
	// ownNode is the node of this PC. It is empty while this GUI runs without one.
	ownNode trust.Member
	// peers, places and addresses go by the key of the node.
	peers       map[string]*peer
	places      map[string]place
	addresses   map[string][]string
	connections int
	// attempt counts how often the person connected; an older one gives up.
	attempt    int
	subscribed map[string]*session
	asked      map[string]askedPermission
	pairing    context.CancelFunc
	// answered are the devices this GUI is comparing numbers with.
	answered map[string]answeredPairing
	// fetched is the folder with the skills that were fetched last.
	fetched string
	// changing serializes edits of the device log and the definitions.
	changing sync.Mutex
}

func New(options Options, emit func(event string, payload any)) (*Link, error) {
	store, err := trust.OpenStore(options.Dir)
	if err != nil {
		return nil, err
	}
	link := &Link{Options: options, store: store, emit: emit, answered: map[string]answeredPairing{}, subscribed: map[string]*session{},
		peers: map[string]*peer{}, places: map[string]place{}, addresses: readPlaces(options.Dir)}
	link.life, link.end = context.WithCancel(context.Background())
	if store.Registry() != nil {
		if link.key, err = trust.OpenKey(options.Dir); err != nil {
			return nil, err
		}
	}
	return link, nil
}

// Close ends the connections.
func (l *Link) Close() {
	l.end()
	l.keepFetched("")
	for _, s := range l.sides() {
		s.Close()
	}
}

type request struct {
	ID     int64           `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

// Serve answers requests until the input ends, which is when the shell is gone.
func Serve(options Options, input io.Reader, output io.Writer) error {
	var writing sync.Mutex
	write := func(message map[string]any) {
		data, err := json.Marshal(message)
		if err != nil {
			data, _ = json.Marshal(map[string]any{"id": message["id"], "error": err.Error()})
		}
		writing.Lock()
		defer writing.Unlock()
		_, _ = output.Write(append(data, '\n'))
	}
	link, err := New(options, func(event string, payload any) { write(map[string]any{"event": event, "payload": payload}) })
	if err != nil {
		return err
	}
	defer link.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	reader := bufio.NewReader(input)
	for {
		line, err := reader.ReadBytes('\n')
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		var call request
		if err := json.Unmarshal(line, &call); err != nil {
			return fmt.Errorf("invalid request: %w", err)
		}
		go func() {
			result, err := link.Handle(ctx, call.Method, call.Params)
			if err != nil {
				write(map[string]any{"id": call.ID, "error": err.Error()})
				return
			}
			write(map[string]any{"id": call.ID, "result": result})
		}()
	}
}

type params struct {
	URL    string          `json:"url"`
	Code   string          `json:"code"`
	Key    string          `json:"key"`
	Keys   []string        `json:"keys"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Path   string          `json:"path"`
	// Command is one that gets skills.
	Command string          `json:"command"`
	Kind    string          `json:"kind"`
	ID      string          `json:"id"`
	Value   json.RawMessage `json:"value"`
	Renew   bool            `json:"renew"`
	SHA256  string          `json:"sha256"`
	// Node says that this GUI runs a node, which can do without the Hub.
	Node bool `json:"node"`
}

func (l *Link) Handle(ctx context.Context, method string, raw json.RawMessage) (any, error) {
	var p params
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, fmt.Errorf("invalid params of %s: %w", method, err)
		}
	}
	switch method {
	case "status":
		return map[string]any{"registered": l.store.Registry() != nil, "hub_url": l.store.HubURL()}, nil
	case "connect":
		return l.connect(ctx, p.URL, p.Node)
	case "set_up":
		return l.setUp(ctx, p.URL, p.Code)
	case "pair":
		return l.pair(ctx, p.URL)
	case "pair_cancel":
		l.mu.Lock()
		cancel := l.pairing
		l.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		return nil, nil
	case "recover":
		return l.recover(ctx, p.URL, p.Code)
	case "rpc":
		return l.rpc(ctx, p.Method, p.Params)
	case "http_get":
		return l.get(ctx, p.Path)
	case "image":
		// Bytes become base64 in the JSON answer.
		return l.image(ctx, p.SHA256)
	case "inspect_folder":
		return inspectFolder(p.Path)
	case "fetch_skills":
		return l.fetchSkills(ctx, p.Command)
	case "prepare_node":
		return l.prepareNode(ctx, p.Renew)
	}
	s, err := l.connected()
	if err != nil {
		return nil, err
	}
	switch method {
	case "devices":
		return l.devices(), nil
	case "revoke":
		return l.devicesAfter(l.revoke(ctx, s, p.Keys))
	case "new_codes":
		return l.newCodes(ctx, s)
	case "pairings":
		return l.pairings(ctx, s)
	case "pair_answer":
		return nil, l.answer(ctx, s, p.Key)
	case "pair_accept":
		return nil, l.accept(ctx, s, p.Key)
	case "pair_reject":
		return s.call(ctx, "pairings.reject", map[string]any{"key": p.Key})
	case "definitions":
		return l.definitions(ctx, s)
	case "put_definition":
		return nil, l.putDefinition(ctx, s, p.Kind, p.ID, p.Value)
	case "delete_definition":
		return nil, l.deleteDefinition(ctx, s, p.Kind, p.ID)
	}
	return nil, fmt.Errorf("unknown method %s", method)
}

func (l *Link) connected() (*session, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.session == nil {
		return nil, errNoHub
	}
	return l.session, nil
}

func (l *Link) ownKey() *trust.Key {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.key
}

// connect opens the connection, or says what has to happen first: "set_up" for
// a new Hub, "join" for one that does not know this GUI. While the known Hub is
// away it also succeeds if there may be nodes, and connects when that is back.
func (l *Link) connect(ctx context.Context, address string, withNode bool) (any, error) {
	address, err := hubclient.NormalizeURL(address)
	if err != nil {
		return nil, err
	}
	notice := ""
	if registry := l.store.Registry(); registry != nil {
		l.mu.Lock()
		l.attempt++
		attempt := l.attempt
		l.mu.Unlock()
		known := address == l.store.HubURL()
		if withNode {
			l.findNode()
		}
		err := l.open(ctx, address, registry, attempt)
		if err != nil {
			notice = refusal(err)
		}
		l.mu.Lock()
		stays := l.canStay()
		l.mu.Unlock()
		if err != nil && notice == "" && stays {
			l.followNodes()
			go l.reconnect(attempt)
		}
		if err != nil && notice == "" && !(stays && known) {
			return nil, err
		}
		if notice == "" {
			return map[string]any{"state": "connected", "hub_url": address, "hub": registry.Hub(), "online": err == nil}, nil
		}
	}
	key, err := trust.NewKey()
	if err != nil {
		return nil, err
	}
	_, status, err := hubclient.Probe(ctx, key, address)
	if err != nil {
		return nil, explain(err)
	}
	state := "join"
	if !status.SetUp {
		state = "set_up"
		if notice != "" {
			notice = "この Hub は、いま使っている登録を持っていません。Hub を作り直した覚えがなければ、セットアップせずに接続先を確かめてください"
		}
	}
	return map[string]any{"state": state, "hub_url": address, "notice": notice}, nil
}

func explain(err error) error {
	if strings.Contains(err.Error(), "does not look like a TLS handshake") {
		return errors.New("接続先は、このバージョンの Pod Harness Hub ではありません。Hub を更新してください")
	}
	return err
}

// enroll runs one way of becoming registered. The new key replaces the old one
// only when it worked, so a failed attempt leaves the present registration.
func (l *Link) enroll(ctx context.Context, address string, way func(*hubclient.Client, hubclient.Status, *trust.Key) (*trust.Registry, error)) error {
	address, err := hubclient.NormalizeURL(address)
	if err != nil {
		return err
	}
	key, err := trust.NewKey()
	if err != nil {
		return err
	}
	client, status, err := hubclient.Probe(ctx, key, address)
	if err != nil {
		return explain(err)
	}
	defer client.CloseIdle()
	registry, err := way(client, status, key)
	if err != nil {
		return err
	}
	l.mu.Lock()
	closing := []*session{}
	if l.session != nil {
		closing = append(closing, l.session)
	}
	for _, p := range l.peers {
		closing = append(closing, l.forget(p)...)
	}
	l.session, l.ownNode = nil, trust.Member{}
	l.places, l.addresses = map[string]place{}, map[string][]string{}
	l.attempt++
	l.mu.Unlock()
	for _, s := range closing {
		s.Close()
	}
	if err := key.Save(l.Dir); err != nil {
		return err
	}
	if err := l.store.Pin(address, registry); err != nil {
		return err
	}
	l.mu.Lock()
	l.key = key
	l.mu.Unlock()
	return nil
}

func (l *Link) setUp(ctx context.Context, address, code string) (any, error) {
	var codes []string
	err := l.enroll(ctx, address, func(client *hubclient.Client, _ hubclient.Status, key *trust.Key) (registry *trust.Registry, err error) {
		codes, registry, err = hubclient.SetUp(ctx, client, key, l.Name, code)
		return registry, err
	})
	return map[string]any{"codes": codes}, err
}

func (l *Link) recover(ctx context.Context, address, code string) (any, error) {
	return nil, l.enroll(ctx, address, func(client *hubclient.Client, status hubclient.Status, key *trust.Key) (*trust.Registry, error) {
		return hubclient.Recover(ctx, client, status, key, l.Name, code)
	})
}

func (l *Link) pair(ctx context.Context, address string) (any, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	l.mu.Lock()
	if l.pairing != nil {
		l.pairing()
	}
	l.pairing = cancel
	l.mu.Unlock()
	err := l.enroll(ctx, address, func(client *hubclient.Client, _ hubclient.Status, key *trust.Key) (*trust.Registry, error) {
		device := trust.Device{Key: key.ID(), Role: trust.RoleGUI, Name: l.Name}
		return hubclient.Pair(ctx, client, device, func(number string) { l.emit("pairing-number", number) })
	})
	if errors.Is(err, context.Canceled) {
		err = errors.New("登録を取りやめました")
	}
	return nil, err
}
