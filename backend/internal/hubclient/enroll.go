package hubclient

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/minetake01/pod-harness/backend/internal/conn"
	"github.com/minetake01/pod-harness/backend/internal/trust"
)

const (
	defaultPort = "8080"
	pairingPoll = time.Second
)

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
	probe, err := conn.Stranger(key, address, func(hub string) { seen = hub })
	if err != nil {
		return nil, status, err
	}
	defer probe.CloseIdle()
	if err := probe.JSON(ctx, http.MethodGet, "/api/setup", nil, &status); err != nil {
		return nil, status, err
	}
	client, err := Dial(key, address, seen)
	return client, status, err
}

// SetUp makes the device the first GUI of a new Hub and returns the backup
// codes, which exist nowhere else.
func SetUp(ctx context.Context, client *Client, key *trust.Key, name, code string) ([]string, *trust.Registry, error) {
	proof, err := trust.SetupProof(code, "gui", client.Peer, key.ID())
	if err != nil {
		return nil, nil, err
	}
	expected, err := trust.SetupProof(code, "hub", client.Peer, key.ID())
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
	codes, set, err := trust.NewCodes(client.Peer, key.ID())
	if err != nil {
		return nil, nil, err
	}
	entry, err := trust.Found(key, name, client.Peer, set)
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
	request, err := recovery.SignRequest(client.Peer, key.ID())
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
	entry, err := recovery.SignAdd(registry, client.Peer, trust.Device{Key: key.ID(), Role: trust.RoleGUI, Name: name})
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
	var refused *conn.Error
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
			var refused *conn.Error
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
			show(trust.PairingNumber(device, client.Peer, genesis, nonce, state.GUINonce))
			if err := client.JSON(ctx, http.MethodPut, "/api/pairing", map[string]any{"nonce": nonce}, nil); err != nil {
				return nil, err
			}
		case "registered":
			registry, err := trust.ReadLog(state.Log)
			if err != nil {
				return nil, err
			}
			member, ok := registry.Active(device.Key)
			if genesis == "" || registry.Genesis() != genesis || registry.Hub() != client.Peer || !ok || member.Device != device {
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
