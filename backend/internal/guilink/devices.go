package guilink

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/minetake01/pi-nest/backend/internal/definitions"
	"github.com/minetake01/pi-nest/backend/internal/hubconn"
	"github.com/minetake01/pi-nest/backend/internal/trust"
)

const changeAttempts = 3

func isConflict(err error) bool {
	var refused *hubconn.Error
	return errors.As(err, &refused) && refused.Status == http.StatusConflict
}

// change signs an entry for the device log. When another GUI was faster it is
// made anew on top of that change.
func (l *Link) change(ctx context.Context, s *session, make func(*trust.Registry, *trust.Key) (trust.Signed, error)) error {
	l.changing.Lock()
	defer l.changing.Unlock()
	for attempt := 1; ; attempt++ {
		registry := l.store.Registry()
		entry, err := make(registry, l.ownKey())
		if err != nil {
			return err
		}
		// Checked here first, for the plainer message.
		if _, err := registry.Append(entry); err != nil {
			return err
		}
		log, err := s.client.AddEntry(ctx, entry)
		if isConflict(err) && attempt < changeAttempts {
			log, err = s.client.Devices(ctx)
			if err == nil {
				if _, err = l.store.Follow(log); err == nil {
					continue
				}
			}
		}
		if err != nil {
			return err
		}
		_, err = l.store.Follow(log)
		return err
	}
}

func (l *Link) devices() map[string]any {
	registry := l.store.Registry()
	return map[string]any{"devices": registry.Members(), "self": l.ownKey().ID(), "codes_left": registry.UnusedCodes()}
}

func (l *Link) devicesAfter(err error) (any, error) {
	if err != nil {
		return nil, err
	}
	return l.devices(), nil
}

// revoke also removes the nodes those GUIs brought along: they are on the same
// lost PC. Definitions a revoked GUI signed are signed again, or no node would
// accept them any more.
func (l *Link) revoke(ctx context.Context, s *session, keys []string) error {
	before := l.store.Registry()
	all := slices.Clone(keys)
	for _, member := range before.Members() {
		if !member.Revoked && member.With != "" && slices.Contains(keys, member.With) && !slices.Contains(all, member.Key) {
			all = append(all, member.Key)
		}
	}
	if slices.Contains(all, l.ownKey().ID()) {
		return errors.New("使用中の GUI は取り消せません。別の GUI から取り消してください")
	}
	resign := func() error {
		return l.editDefinitions(ctx, s, before, func(bundle definitions.Bundle, manifest definitions.Manifest, key *trust.Key) (*definitions.Bundle, error) {
			if bundle.Manifest == nil || !slices.Contains(all, bundle.Manifest.Signer) {
				return nil, nil
			}
			update, err := manifest.Resign(key)
			return &update, err
		})
	}
	if err := resign(); err != nil {
		return err
	}
	if err := l.change(ctx, s, func(registry *trust.Registry, key *trust.Key) (trust.Signed, error) {
		return registry.SignRevoke(key, all)
	}); err != nil {
		return err
	}
	// The revoked GUI may have been quick to sign once more.
	return resign()
}

func (l *Link) newCodes(ctx context.Context, s *session) (any, error) {
	registry := l.store.Registry()
	codes, set, err := trust.NewCodes(registry.Hub(), registry.Founder())
	if err != nil {
		return nil, err
	}
	err = l.change(ctx, s, func(registry *trust.Registry, key *trust.Key) (trust.Signed, error) {
		return registry.SignCodes(key, set)
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"codes": codes}, nil
}

// prepareNode registers the node of this PC and hands it the device log. Only a
// person may bring a revoked node back, as a new device. A node that is registered
// needs no Hub for this.
func (l *Link) prepareNode(ctx context.Context, renew bool) (any, error) {
	key, err := trust.OpenKey(l.NodeDir)
	if err != nil {
		return nil, err
	}
	if l.store.Registry().Revoked(key.ID()) {
		if !renew {
			return nil, errors.New("この PC のノードは、別の GUI から取り消されています。「再開」を押すと、新しく登録し直します")
		}
		if key, err = trust.ReplaceKey(l.NodeDir); err != nil {
			return nil, err
		}
	}
	if _, ok := l.store.Registry().Active(key.ID()); !ok {
		s, err := l.connected()
		if err != nil {
			return nil, err
		}
		device := trust.Device{Key: key.ID(), Role: trust.RoleNode, Name: l.NodeName, SealKey: key.SealID(), With: l.ownKey().ID()}
		if err := l.change(ctx, s, func(registry *trust.Registry, own *trust.Key) (trust.Signed, error) {
			return registry.SignAdd(own, device)
		}); err != nil {
			return nil, err
		}
	}
	store, err := trust.OpenStore(l.NodeDir)
	if err != nil {
		return nil, err
	}
	registry := l.store.Registry()
	if err := store.Pin(l.store.HubURL(), registry); err != nil {
		return nil, err
	}
	member, ok := registry.Active(key.ID())
	if !ok || member.Role != trust.RoleNode {
		return nil, errors.New("この PC のノードを登録できませんでした")
	}
	l.useNode(member)
	return map[string]any{"name": member.Name}, nil
}

func (l *Link) useNode(node trust.Member) {
	l.mu.Lock()
	l.ownNode = node
	l.mu.Unlock()
	l.followNodes()
	l.wakePeers()
}

// findNode looks for the node of this PC, which may be running already.
func (l *Link) findNode() {
	key, err := trust.OpenKey(l.NodeDir)
	if err != nil {
		return
	}
	if node, ok := l.store.Registry().Active(key.ID()); ok {
		l.useNode(node)
	}
}

// answeredPairing is a device as it was when this GUI answered it. What the Hub
// says about it later cannot change what the person agrees to.
type answeredPairing struct {
	device     trust.Device
	commitment []byte
	nonce      []byte
}

type waitingDevice struct {
	Device     trust.Device `json:"device"`
	Commitment []byte       `json:"commitment"`
	AnsweredBy string       `json:"answered_by"`
	Nonce      []byte       `json:"nonce"`
}

func (s *session) waiting(ctx context.Context) ([]waitingDevice, error) {
	raw, err := s.call(ctx, "pairings.list", nil)
	if err != nil {
		return nil, err
	}
	var body struct {
		Pairings []waitingDevice `json:"pairings"`
	}
	err = json.Unmarshal(raw, &body)
	return body.Pairings, err
}

func (l *Link) pairings(ctx context.Context, s *session) (any, error) {
	waiting, err := s.waiting(ctx)
	if err != nil {
		return nil, err
	}
	registry := l.store.Registry()
	result := []map[string]any{}
	for _, item := range waiting {
		l.mu.Lock()
		answered, mine := l.answered[item.Device.Key]
		l.mu.Unlock()
		view := map[string]any{"key": item.Device.Key, "name": item.Device.Name, "role": item.Device.Role, "state": "new", "number": ""}
		switch {
		case mine && string(answered.commitment) == string(item.Commitment):
			view["name"], view["role"], view["state"] = answered.device.Name, answered.device.Role, "comparing"
			if len(item.Nonce) > 0 {
				if string(trust.PairingCommitment(answered.device, item.Nonce)) != string(answered.commitment) {
					return nil, fmt.Errorf("%s の登録情報が途中で変わりました。登録しないでください", answered.device.Name)
				}
				view["number"] = trust.PairingNumber(answered.device, registry.Hub(), registry.Genesis(), item.Nonce, answered.nonce)
			}
		case item.AnsweredBy != "":
			view["state"] = "elsewhere"
		}
		result = append(result, view)
	}
	return map[string]any{"pairings": result}, nil
}

func (l *Link) answer(ctx context.Context, s *session, key string) error {
	waiting, err := s.waiting(ctx)
	if err != nil {
		return err
	}
	for _, item := range waiting {
		if item.Device.Key != key {
			continue
		}
		answered := answeredPairing{device: item.Device, commitment: item.Commitment, nonce: trust.PairingNonce()}
		if _, err := s.call(ctx, "pairings.answer", map[string]any{"key": key, "nonce": answered.nonce}); err != nil {
			return err
		}
		l.mu.Lock()
		l.answered[key] = answered
		l.mu.Unlock()
		// The Hub announced the answer before this GUI had noted it.
		l.emit("hub-event", map[string]any{"method": "hub.pairings_changed", "params": nil})
		return nil
	}
	return errors.New("この機器はもう待っていません")
}

func (l *Link) accept(ctx context.Context, s *session, key string) error {
	l.mu.Lock()
	answered, ok := l.answered[key]
	l.mu.Unlock()
	if !ok {
		return errors.New("番号を確認していない機器は登録できません")
	}
	return l.change(ctx, s, func(registry *trust.Registry, own *trust.Key) (trust.Signed, error) {
		return registry.SignAdd(own, answered.device)
	})
}

func (l *Link) readDefinitions(ctx context.Context, s *session, registry *trust.Registry) (definitions.Bundle, definitions.Manifest, error) {
	var bundle definitions.Bundle
	if err := s.client.JSON(ctx, http.MethodGet, "/api/definitions", nil, &bundle); err != nil {
		return bundle, definitions.Manifest{}, err
	}
	manifest, err := bundle.Open(registry)
	if err != nil {
		return bundle, manifest, err
	}
	return bundle, manifest, l.store.Accept(bundle.Seen(manifest))
}

func (l *Link) definitions(ctx context.Context, s *session) (any, error) {
	bundle, manifest, err := l.readDefinitions(ctx, s, l.store.Registry())
	if err != nil {
		return nil, err
	}
	skills, err := bundle.Skills(manifest)
	if err != nil {
		return nil, err
	}
	servers, err := bundle.Servers(manifest)
	return map[string]any{"skills": skills, "mcp_servers": servers}, err
}

func (l *Link) editDefinitions(ctx context.Context, s *session, registry *trust.Registry, edit func(definitions.Bundle, definitions.Manifest, *trust.Key) (*definitions.Bundle, error)) error {
	for attempt := 1; ; attempt++ {
		bundle, manifest, err := l.readDefinitions(ctx, s, registry)
		if err != nil {
			return err
		}
		update, err := edit(bundle, manifest, l.ownKey())
		if err != nil || update == nil {
			return err
		}
		err = s.client.JSON(ctx, http.MethodPut, "/api/definitions", update, nil)
		if !isConflict(err) || attempt == changeAttempts {
			return err
		}
	}
}

func (l *Link) putDefinition(ctx context.Context, s *session, kind, id string, value json.RawMessage) error {
	return l.editDefinitions(ctx, s, l.store.Registry(), func(bundle definitions.Bundle, manifest definitions.Manifest, key *trust.Key) (*definitions.Bundle, error) {
		update, err := bundle.Put(key, manifest, kind, id, value)
		return &update, err
	})
}

func (l *Link) deleteDefinition(ctx context.Context, s *session, kind, id string) error {
	return l.editDefinitions(ctx, s, l.store.Registry(), func(_ definitions.Bundle, manifest definitions.Manifest, key *trust.Key) (*definitions.Bundle, error) {
		update, err := manifest.Delete(key, kind, id)
		return &update, err
	})
}
