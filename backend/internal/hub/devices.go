package hub

import (
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/minetake01/pi-nest/backend/internal/domain"
	"github.com/minetake01/pi-nest/backend/internal/trust"
)

const (
	pairingLife = 10 * time.Minute
	// Anyone who reaches the Hub can ask to join, so the requests are few and
	// small.
	maxPairings      = 20
	maxEnrollmentLen = 1 << 20
)

// pairing is a device that asks to join. The Hub only carries the values; both
// ends check them and a person compares the number they lead to.
type pairing struct {
	device     trust.Device
	commitment []byte
	at         time.Time
	guiNonce   []byte
	answeredBy string
	nonce      []byte
}

type pairings struct {
	mu      sync.Mutex
	waiting map[string]*pairing
}

func (p *pairings) prune() {
	for key, waiting := range p.waiting {
		if time.Since(waiting.at) > pairingLife {
			delete(p.waiting, key)
		}
	}
}

func (p *pairings) list() []map[string]any {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.prune()
	result := []map[string]any{}
	for _, waiting := range p.waiting {
		result = append(result, map[string]any{
			"device": waiting.device, "commitment": waiting.commitment, "answered_by": waiting.answeredBy, "nonce": waiting.nonce,
		})
	}
	return result
}

// enrollment serves devices that are not registered yet. They have proved their
// key and nothing else.
func (h *Hub) enrollment(mux *http.ServeMux) {
	handle := func(pattern string, serve func(c *call, key string) error) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			key, ok := trust.PeerKey(r.TLS)
			err := error(domain.Unauthorized("A PiNest device has to identify itself"))
			if ok {
				err = serve(&call{Request: r, w: w, query: r.URL.Query()}, key)
			}
			if err != nil {
				h.sendError(w, err)
			}
		})
	}
	handle("GET /api/setup", h.getSetup)
	handle("POST /api/setup", h.postSetup)
	handle("POST /api/recovery", h.postRecovery)
	handle("POST /api/pairing", h.postPairing)
	handle("PUT /api/pairing", h.putPairing)
	handle("GET /api/pairing", h.getPairing)
	handle("DELETE /api/pairing", h.deletePairing)
}

func (c *call) read(target any) error {
	data, err := c.body(maxEnrollmentLen)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, target); err != nil {
		return domain.HTTPError(400, "invalid_json", "Request body is not valid JSON")
	}
	return nil
}

func refuse(err error) error { return domain.HTTPError(403, "refused", err.Error()) }

func (h *Hub) getSetup(c *call, _ string) error {
	registry := h.Devices.Registry()
	if registry == nil {
		return c.send(200, map[string]any{"set_up": false})
	}
	return c.send(200, map[string]any{"set_up": true, "code_salt": registry.CodeSalt()})
}

// postSetup takes the first GUI. Without an entry it only shows that both sides
// know the code, so that the GUI makes its backup codes for the right Hub.
func (h *Hub) postSetup(c *call, key string) error {
	var body struct {
		Proof []byte        `json:"proof"`
		Entry *trust.Signed `json:"entry"`
	}
	if err := c.read(&body); err != nil {
		return err
	}
	h.enrolling.Lock()
	defer h.enrolling.Unlock()
	if h.Devices.Registry() != nil {
		return refuse(errors.New("この Hub はすでにセットアップされています"))
	}
	expected, err := trust.SetupProof(h.SetupCode, "gui", h.Key.ID(), key)
	if err != nil {
		return err
	}
	if !trust.SameProof(expected, body.Proof) {
		return refuse(errors.New("登録コードが違います。Hub を起動したときに表示された最新のコードを入力してください"))
	}
	if body.Entry == nil {
		proof, err := trust.SetupProof(h.SetupCode, "hub", h.Key.ID(), key)
		if err != nil {
			return err
		}
		return c.send(200, map[string]any{"proof": proof})
	}
	registry, err := trust.ReadLog([]trust.Signed{*body.Entry})
	if err != nil {
		return refuse(err)
	}
	if registry.Hub() != h.Key.ID() || registry.Founder() != key {
		return refuse(errors.New("the first entry is not about this Hub and this GUI"))
	}
	if err := h.Devices.Pin("", registry); err != nil {
		return err
	}
	h.log("set up by %s", registry.Members()[0].Name)
	return c.send(200, map[string]any{"log": registry.Log()})
}

// postRecovery shows the device log to someone with a backup code, and takes
// the entry by which the code registers their GUI.
func (h *Hub) postRecovery(c *call, key string) error {
	var body struct {
		Request trust.Signed  `json:"request"`
		Entry   *trust.Signed `json:"entry"`
	}
	if err := c.read(&body); err != nil {
		return err
	}
	request, err := body.Request.OpenRequest()
	if err != nil {
		return refuse(err)
	}
	registry := h.Devices.Registry()
	if registry == nil || request.Hub != h.Key.ID() || request.GUI != key || !registry.HasUnusedCode(body.Request.Signer) {
		return refuse(errors.New("このバックアップコードは使えません。使用済みか、作り直す前のコードです"))
	}
	if body.Entry != nil {
		if body.Entry.Signer != body.Request.Signer {
			return refuse(errors.New("the entry is not signed by the backup code"))
		}
		if err := h.appendDevice(*body.Entry); err != nil {
			return err
		}
	}
	return c.send(200, map[string]any{"log": h.Devices.Registry().Log()})
}

func (h *Hub) appendDevice(entry trust.Signed) error {
	err := h.Devices.Append(entry)
	if errors.Is(err, trust.ErrConflict) {
		return domain.HTTPError(409, "device_log_conflict", err.Error())
	}
	if err != nil {
		return refuse(err)
	}
	h.relay.devicesChanged()
	return nil
}

func (h *Hub) getDevices(c *call) error {
	return c.send(200, map[string]any{"log": h.Devices.Registry().Log()})
}

func (h *Hub) postDevice(c *call) error {
	var body struct {
		Entry trust.Signed `json:"entry"`
	}
	if err := c.read(&body); err != nil {
		return err
	}
	if body.Entry.Signer != c.who.key {
		return refuse(errors.New("the entry is signed by another device"))
	}
	if err := h.appendDevice(body.Entry); err != nil {
		return err
	}
	return h.getDevices(c)
}

func (h *Hub) postPairing(c *call, key string) error {
	var body struct {
		Device     trust.Device `json:"device"`
		Commitment []byte       `json:"commitment"`
	}
	if err := c.read(&body); err != nil {
		return err
	}
	if body.Device.Key != key || len(body.Commitment) != 32 || len(body.Device.Name) > 200 || body.Device.With != "" {
		return refuse(errors.New("the device describes itself wrongly"))
	}
	registry := h.Devices.Registry()
	if registry == nil {
		return refuse(errors.New("この Hub はまだセットアップされていません。先に GUI からセットアップしてください"))
	}
	if registry.Revoked(key) {
		return refuse(errors.New("この機器の鍵は取り消されています"))
	}
	h.pairings.mu.Lock()
	h.pairings.prune()
	full := len(h.pairings.waiting) >= maxPairings && h.pairings.waiting[key] == nil
	if !full {
		h.pairings.waiting[key] = &pairing{device: body.Device, commitment: body.Commitment, at: time.Now()}
	}
	h.pairings.mu.Unlock()
	if full {
		return domain.HTTPError(429, "too_many_pairings", "登録待ちの機器が多すぎます。しばらくしてからやり直してください")
	}
	h.relay.pairingsChanged()
	return c.send(200, map[string]any{})
}

func (h *Hub) putPairing(c *call, key string) error {
	var body struct {
		Nonce []byte `json:"nonce"`
	}
	if err := c.read(&body); err != nil {
		return err
	}
	h.pairings.mu.Lock()
	waiting := h.pairings.waiting[key]
	known := waiting != nil && waiting.guiNonce != nil && len(body.Nonce) == 32
	if known {
		waiting.nonce = body.Nonce
	}
	h.pairings.mu.Unlock()
	if !known {
		return refuse(errors.New("no GUI has answered this device"))
	}
	h.relay.pairingsChanged()
	return c.send(200, map[string]any{})
}

func (h *Hub) getPairing(c *call, key string) error {
	registry := h.Devices.Registry()
	if registry != nil {
		if _, ok := registry.Active(key); ok {
			return c.send(200, map[string]any{"state": "registered", "log": registry.Log()})
		}
	}
	h.pairings.mu.Lock()
	h.pairings.prune()
	answer := map[string]any{"state": "gone"}
	if waiting := h.pairings.waiting[key]; waiting != nil {
		answer["state"] = "waiting"
		if waiting.guiNonce != nil {
			answer = map[string]any{"state": "answered", "gui_nonce": waiting.guiNonce, "genesis": registry.Genesis()}
		}
	}
	h.pairings.mu.Unlock()
	return c.send(200, answer)
}

func (h *Hub) deletePairing(c *call, key string) error {
	h.dropPairing(key)
	return c.send(200, map[string]any{})
}

func (h *Hub) dropPairing(key string) {
	h.pairings.mu.Lock()
	delete(h.pairings.waiting, key)
	h.pairings.mu.Unlock()
	h.relay.pairingsChanged()
}

// handlePairings answers a GUI. The first GUI to answer a device keeps it: a
// second nonce would break the number the device already shows.
func (h *Hub) handlePairings(who principal, method string, raw json.RawMessage) (result any, ok bool, err error) {
	var params struct {
		Key   string `json:"key"`
		Nonce []byte `json:"nonce"`
	}
	if method == "pairings.answer" || method == "pairings.reject" {
		if err := json.Unmarshal(raw, &params); err != nil {
			return nil, true, domain.Invalid("params", err.Error())
		}
	}
	switch method {
	case "pairings.list":
		return map[string]any{"pairings": h.pairings.list()}, true, nil
	case "pairings.reject":
		h.dropPairing(params.Key)
		return map[string]any{"ok": true}, true, nil
	case "pairings.answer":
		h.pairings.mu.Lock()
		waiting := h.pairings.waiting[params.Key]
		if waiting == nil || waiting.guiNonce != nil || len(params.Nonce) != 32 {
			h.pairings.mu.Unlock()
			return nil, true, domain.Invalid("params.key", "この機器はもう待っていないか、すでに確認中です。機器側でやり直してください")
		}
		waiting.guiNonce, waiting.answeredBy = params.Nonce, who.key
		h.pairings.mu.Unlock()
		h.relay.pairingsChanged()
		return map[string]any{"ok": true}, true, nil
	}
	return nil, false, nil
}
