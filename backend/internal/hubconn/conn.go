// Package hubconn is how a device reaches the Hub: over TLS, with the keys of
// both sides checked, and the steps by which a new device is registered.
package hubconn

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gorilla/websocket"

	"github.com/minetake01/pi-nest/backend/internal/trust"
)

const (
	defaultPort = "8080"
	// maxResponseBytes is the Hub's own limit for a context snapshot.
	maxResponseBytes = 64 << 20
	pairingPoll      = time.Second
	// maxConnections lets a screen ask for all parts of a long context at once
	// without a TLS connection for each.
	maxConnections = 8
)

// Error is a refusal of the Hub.
type Error struct {
	Status  int
	Code    string
	Message string
}

func (e *Error) Error() string { return e.Message }

// Client talks to one Hub, or to one node, whose key is known.
type Client struct {
	URL    string
	HubKey string
	tls    *tls.Config
	dial   dialer
	http   *http.Client
}

type dialer func(ctx context.Context, network, address string) (net.Conn, error)

var network dialer = (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 15 * time.Second}).DialContext

// NormalizeURL accepts what a person types for the Hub: a host is enough.
func NormalizeURL(text string) (string, error) {
	text = strings.TrimSpace(text)
	if _, rest, ok := strings.Cut(text, "://"); ok {
		text = rest
	}
	parsed, err := url.Parse("https://" + text)
	if err != nil || parsed.Hostname() == "" || strings.Trim(parsed.Path, "/") != "" {
		return "", fmt.Errorf("Hub の場所は 192.168.1.10:8080 のように入力してください")
	}
	port := parsed.Port()
	if port == "" {
		port = defaultPort
	}
	return "https://" + net.JoinHostPort(parsed.Hostname(), port), nil
}

// Dial prepares a client for the Hub with that key; any other is refused.
func Dial(key *trust.Key, address, hub string) (*Client, error) {
	return newClient(key, address, hub, network)
}

func newClient(key *trust.Key, address, peer string, dial dialer) (*Client, error) {
	config, err := key.ClientTLS(peer)
	if err != nil {
		return nil, err
	}
	return &Client{URL: address, HubKey: peer, tls: config, dial: dial, http: &http.Client{Transport: transport(config, dial)}}, nil
}

func transport(config *tls.Config, dial dialer) *http.Transport {
	return &http.Transport{
		TLSClientConfig: config, TLSHandshakeTimeout: 10 * time.Second, IdleConnTimeout: 90 * time.Second,
		MaxConnsPerHost: maxConnections, MaxIdleConnsPerHost: maxConnections,
		DialContext: dial,
	}
}

func (c *Client) HTTP() *http.Client { return c.http }

func (c *Client) WebSocket(ctx context.Context) (*websocket.Conn, error) {
	dialer := websocket.Dialer{TLSClientConfig: c.tls, HandshakeTimeout: 20 * time.Second, NetDialContext: c.dial}
	ws, response, err := dialer.DialContext(ctx, "wss"+strings.TrimPrefix(c.URL, "https")+"/ws", nil)
	if err != nil && response != nil {
		return nil, readError(response)
	}
	return ws, err
}

func readError(response *http.Response) error {
	failure := &Error{Status: response.StatusCode, Message: response.Status}
	var envelope struct {
		Error struct{ Code, Message string } `json:"error"`
	}
	if json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&envelope) == nil && envelope.Error.Message != "" {
		failure.Code, failure.Message = envelope.Error.Code, envelope.Error.Message
	}
	return failure
}

func (c *Client) JSON(ctx context.Context, method, path string, body, result any) error {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(data)
	}
	data, err := c.do(ctx, method, path, reader)
	if err != nil || result == nil {
		return err
	}
	return json.Unmarshal(data, result)
}

func (c *Client) do(ctx context.Context, method, path string, body io.Reader) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, method, c.URL+path, body)
	if err != nil {
		return nil, err
	}
	response, err := c.http.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, readError(response)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxResponseBytes {
		return nil, fmt.Errorf("the Hub's answer is too large")
	}
	return data, nil
}

// Snapshot reads one object of the write-once store and checks that it is the
// one asked for.
func (c *Client) Snapshot(ctx context.Context, digest string) ([]byte, error) {
	data, err := c.do(ctx, http.MethodGet, "/api/snapshots/"+url.PathEscape(digest), nil)
	if err != nil {
		return nil, err
	}
	if sum := sha256.Sum256(data); hex.EncodeToString(sum[:]) != digest {
		return nil, fmt.Errorf("snapshot %s does not match its digest", digest)
	}
	return data, nil
}

// PutDefinitionArchive uploads the archive of a definition by its digest.
func (c *Client) PutDefinitionArchive(ctx context.Context, digest string, data []byte) error {
	_, err := c.do(ctx, http.MethodPut, "/api/definitions/archives/"+url.PathEscape(digest), bytes.NewReader(data))
	return err
}

// DefinitionArchive downloads the archive of a definition and checks that it
// is the one asked for.
func (c *Client) DefinitionArchive(ctx context.Context, digest string) ([]byte, error) {
	data, err := c.do(ctx, http.MethodGet, "/api/definitions/archives/"+url.PathEscape(digest), nil)
	if err != nil {
		return nil, err
	}
	if sum := sha256.Sum256(data); hex.EncodeToString(sum[:]) != digest {
		return nil, fmt.Errorf("definition archive %s does not match its digest", digest)
	}
	return data, nil
}

type logAnswer struct {
	Log []trust.Signed `json:"log"`
}

// Devices reads the device log as the Hub shows it.
func (c *Client) Devices(ctx context.Context) ([]trust.Signed, error) {
	var answer logAnswer
	err := c.JSON(ctx, http.MethodGet, "/api/devices", nil, &answer)
	return answer.Log, err
}

// AddEntry hands in one signed change and returns the log after it.
func (c *Client) AddEntry(ctx context.Context, entry trust.Signed) ([]trust.Signed, error) {
	var answer logAnswer
	err := c.JSON(ctx, http.MethodPost, "/api/devices", map[string]any{"entry": entry}, &answer)
	return answer.Log, err
}

// Status is what a Hub tells a device it does not know.
type Status struct {
	SetUp    bool   `json:"set_up"`
	CodeSalt []byte `json:"code_salt"`
}

// Probe meets a Hub for the first time. Nothing vouches for the key it shows
// until a code or a person has.
func Probe(ctx context.Context, key *trust.Key, address string) (*Client, Status, error) {
	var status Status
	seen := ""
	config, err := key.ProbeTLS(func(hub string) { seen = hub })
	if err != nil {
		return nil, status, err
	}
	probe := &Client{URL: address, tls: config, dial: network, http: &http.Client{Transport: transport(config, network)}}
	defer probe.http.CloseIdleConnections()
	if err := probe.JSON(ctx, http.MethodGet, "/api/setup", nil, &status); err != nil {
		return nil, status, err
	}
	client, err := Dial(key, address, seen)
	return client, status, err
}

// SetUp makes the device the first GUI of a new Hub and returns the backup
// codes, which exist nowhere else.
func SetUp(ctx context.Context, client *Client, key *trust.Key, name, code string) ([]string, *trust.Registry, error) {
	proof, err := trust.SetupProof(code, "gui", client.HubKey, key.ID())
	if err != nil {
		return nil, nil, err
	}
	expected, err := trust.SetupProof(code, "hub", client.HubKey, key.ID())
	if err != nil {
		return nil, nil, err
	}
	var answer struct {
		Proof []byte `json:"proof"`
	}
	if err := client.JSON(ctx, http.MethodPost, "/api/setup", map[string]any{"proof": proof}, &answer); err != nil {
		return nil, nil, err
	}
	if !trust.SameProof(expected, answer.Proof) {
		return nil, nil, fmt.Errorf("接続先は、この登録コードを表示した Hub ではありません")
	}
	codes, set, err := trust.NewCodes(client.HubKey, key.ID())
	if err != nil {
		return nil, nil, err
	}
	entry, err := trust.Found(key, name, client.HubKey, set)
	if err != nil {
		return nil, nil, err
	}
	registry, err := trust.ReadLog([]trust.Signed{entry})
	if err != nil {
		return nil, nil, err
	}
	return codes, registry, client.register(ctx, "/api/setup", map[string]any{"proof": proof, "entry": entry})
}

// Recover registers the device as a GUI by one of the backup codes.
func Recover(ctx context.Context, client *Client, status Status, key *trust.Key, name, code string) (*trust.Registry, error) {
	recovery, err := trust.NewRecovery(code, status.CodeSalt)
	if err != nil {
		return nil, err
	}
	request, err := recovery.SignRequest(client.HubKey, key.ID())
	if err != nil {
		return nil, err
	}
	var answer logAnswer
	if err := client.JSON(ctx, http.MethodPost, "/api/recovery", map[string]any{"request": request}, &answer); err != nil {
		return nil, err
	}
	registry, err := trust.ReadLog(answer.Log)
	if err != nil {
		return nil, err
	}
	entry, err := recovery.SignAdd(registry, client.HubKey, trust.Device{Key: key.ID(), Role: trust.RoleGUI, Name: name})
	if err != nil {
		return nil, err
	}
	if registry, err = registry.Append(entry); err != nil {
		return nil, err
	}
	return registry, client.register(ctx, "/api/recovery", map[string]any{"request": request, "entry": entry})
}

const lostAnswerTries = 10

// register hands in the entry that makes this device a member. When the answer
// is lost it asks whether the Hub took the entry: giving up on a key that the
// Hub registered would lock the person out.
func (c *Client) register(ctx context.Context, path string, body any) error {
	err := c.JSON(ctx, http.MethodPost, path, body, nil)
	var refused *Error
	for try := 0; err != nil && !errors.As(err, &refused) && try < lostAnswerTries; try++ {
		time.Sleep(time.Second)
		log, asked := Registered(ctx, c)
		if asked == nil && log != nil {
			return nil
		}
		if asked == nil {
			return err
		}
	}
	return err
}

type pairingState struct {
	State    string         `json:"state"`
	GUINonce []byte         `json:"gui_nonce"`
	Genesis  string         `json:"genesis"`
	Log      []trust.Signed `json:"log"`
}

// Registered returns the log if this Hub already knows the device's key.
func Registered(ctx context.Context, client *Client) ([]trust.Signed, error) {
	var state pairingState
	err := client.JSON(ctx, http.MethodGet, "/api/pairing", nil, &state)
	return state.Log, err
}

// Pair asks a registered GUI to let the device in. show gets the number that a
// person compares with the one on that GUI. It returns once they agreed.
func Pair(ctx context.Context, client *Client, device trust.Device, show func(number string)) (*trust.Registry, error) {
	nonce := trust.PairingNonce()
	request := map[string]any{"device": device, "commitment": trust.PairingCommitment(device, nonce)}
	if err := client.JSON(ctx, http.MethodPost, "/api/pairing", request, nil); err != nil {
		return nil, err
	}
	finished := false
	defer func() {
		if !finished {
			// The caller's context may be what ended the wait.
			cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = client.JSON(cleanup, http.MethodDelete, "/api/pairing", nil, nil)
		}
	}()
	genesis, lost := "", 0
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(pairingPoll):
		}
		var state pairingState
		if err := client.JSON(ctx, http.MethodGet, "/api/pairing", nil, &state); err != nil {
			var refused *Error
			if lost++; errors.As(err, &refused) || ctx.Err() != nil || lost > lostAnswerTries {
				return nil, err
			}
			continue
		}
		lost = 0
		switch state.State {
		case "answered":
			if genesis != "" {
				continue
			}
			// The number holds for these values, so later ones are not looked at.
			genesis = state.Genesis
			show(trust.PairingNumber(device, client.HubKey, genesis, nonce, state.GUINonce))
			if err := client.JSON(ctx, http.MethodPut, "/api/pairing", map[string]any{"nonce": nonce}, nil); err != nil {
				return nil, err
			}
		case "registered":
			registry, err := trust.ReadLog(state.Log)
			if err != nil {
				return nil, err
			}
			member, ok := registry.Active(device.Key)
			if genesis == "" || registry.Genesis() != genesis || registry.Hub() != client.HubKey || !ok || member.Device != device {
				return nil, fmt.Errorf("Hub が示した登録の内容は、確認した番号と一致しません")
			}
			finished = true
			return registry, nil
		case "gone":
			finished = true
			return nil, errors.New("登録は許可されなかったか、時間切れになりました")
		}
	}
}
