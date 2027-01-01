package trust

import (
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"time"
)

const (
	RoleGUI  = "gui"
	RoleNode = "node"

	entryPurpose = "device-log"
	codePurpose  = "recovery-team"
)

// Device is a member as an entry introduces it.
type Device struct {
	Key  string `json:"key"`
	Role string `json:"role"`
	Name string `json:"name"`
	// SealKey is set for a node: only it receives sealed values.
	SealKey string `json:"seal_key,omitempty"`
	// With is the GUI on the same PC, which registered this node by itself.
	With string `json:"with,omitempty"`
}

type Member struct {
	Device
	AddedAt string `json:"added_at"`
	Revoked bool   `json:"revoked"`
	// Recovered says that a backup code brought this GUI in.
	Recovered bool `json:"recovered"`
}

// CodeSet is the public side of the backup codes. Each code's key signs which
// Hub and which founding GUI it belongs to. A person who has only a code can so
// tell the right Hub, and the right log from one the Hub made up around the
// published codes.
type CodeSet struct {
	Salt  []byte `json:"salt"`
	Codes []Code `json:"codes"`
}

type Code struct {
	Key       string `json:"key"`
	Signature []byte `json:"signature"`
}

// entry is one step of the device log. Exactly one of the changes is set; the
// first entry sets Hub, Add and Codes together.
type entry struct {
	Seq    int      `json:"seq"`
	Prev   string   `json:"prev"`
	At     string   `json:"at"`
	Hub    string   `json:"hub,omitempty"`
	Add    *Device  `json:"add,omitempty"`
	Revoke []string `json:"revoke,omitempty"`
	Codes  *CodeSet `json:"codes,omitempty"`
}

// Registry is who belongs together, derived from the log alone: every change is
// signed by a member that could make it, so whoever stores the log cannot add
// to it. It is never modified; a change yields another one.
type Registry struct {
	log     []Signed
	hub     string
	members []Member
	codes   CodeSet
	used    []string
}

func ReadLog(log []Signed) (*Registry, error) {
	registry := &Registry{}
	for index, signed := range log {
		next, err := registry.Append(signed)
		if err != nil {
			return nil, fmt.Errorf("device log entry %d: %w", index, err)
		}
		registry = next
	}
	if len(log) == 0 {
		return nil, fmt.Errorf("the device log is empty")
	}
	return registry, nil
}

func (r *Registry) Log() []Signed     { return r.log }
func (r *Registry) Hub() string       { return r.hub }
func (r *Registry) Members() []Member { return r.members }
func (r *Registry) Founder() string   { return r.members[0].Key }
func (r *Registry) Genesis() string   { return r.log[0].Digest() }
func (r *Registry) CodeSalt() []byte  { return r.codes.Salt }
func (r *Registry) UnusedCodes() int  { return len(r.codes.Codes) - len(r.used) }
func (r *Registry) IsGUI(key string) bool {
	member, ok := r.Active(key)
	return ok && member.Role == RoleGUI
}

func (r *Registry) member(key string) int {
	return slices.IndexFunc(r.members, func(m Member) bool { return m.Key == key })
}

func (r *Registry) Active(key string) (Member, bool) {
	index := r.member(key)
	if index < 0 || r.members[index].Revoked {
		return Member{}, false
	}
	return r.members[index], true
}

func (r *Registry) Revoked(key string) bool {
	index := r.member(key)
	return index >= 0 && r.members[index].Revoked
}

// Node finds the active node of that name; the names of active nodes differ.
func (r *Registry) Node(name string) (Member, bool) {
	for _, member := range r.members {
		if member.Role == RoleNode && member.Name == name && !member.Revoked {
			return member, true
		}
	}
	return Member{}, false
}

func (r *Registry) unusedCode(key string) *Code {
	if slices.Contains(r.used, key) {
		return nil
	}
	for index := range r.codes.Codes {
		if r.codes.Codes[index].Key == key {
			return &r.codes.Codes[index]
		}
	}
	return nil
}

func (r *Registry) HasUnusedCode(key string) bool { return r.unusedCode(key) != nil }

// Append checks one more entry and returns the registry it leads to.
func (r *Registry) Append(signed Signed) (*Registry, error) {
	var e entry
	if err := signed.Open(entryPurpose, &e); err != nil {
		return nil, err
	}
	prev := ""
	if len(r.log) > 0 {
		prev = r.log[len(r.log)-1].Digest()
	}
	if e.Seq != len(r.log) || e.Prev != prev {
		return nil, ErrConflict
	}
	next := &Registry{
		log: append(slices.Clone(r.log), signed), hub: r.hub,
		members: slices.Clone(r.members), codes: r.codes, used: slices.Clone(r.used),
	}
	if len(r.log) == 0 {
		if !isKey(e.Hub) || e.Add == nil || e.Codes == nil || e.Revoke != nil {
			return nil, fmt.Errorf("the first entry must name the Hub, a GUI and the backup codes")
		}
		if e.Add.Role != RoleGUI || e.Add.Key != signed.Signer {
			return nil, fmt.Errorf("the first entry must be signed by the GUI it adds")
		}
		next.hub = e.Hub
		if err := next.add(*e.Add, e.At, false); err != nil {
			return nil, err
		}
		return next, next.setCodes(*e.Codes)
	}
	if e.Hub != "" {
		return nil, fmt.Errorf("the Hub cannot change")
	}
	changes := 0
	for _, set := range []bool{e.Add != nil, e.Revoke != nil, e.Codes != nil} {
		if set {
			changes++
		}
	}
	if changes != 1 {
		return nil, fmt.Errorf("an entry must make exactly one change")
	}
	if r.HasUnusedCode(signed.Signer) {
		if e.Add == nil || e.Add.Role != RoleGUI {
			return nil, fmt.Errorf("a backup code can only add a GUI")
		}
		next.used = append(next.used, signed.Signer)
		return next, next.add(*e.Add, e.At, true)
	}
	if !r.IsGUI(signed.Signer) {
		return nil, fmt.Errorf("the signer is not a registered GUI")
	}
	switch {
	case e.Add != nil:
		return next, next.add(*e.Add, e.At, false)
	case e.Codes != nil:
		return next, next.setCodes(*e.Codes)
	default:
		return next, next.revoke(e.Revoke)
	}
}

// ErrConflict means that the log has moved on since the entry was made.
var ErrConflict = fmt.Errorf("the entry does not follow the device log")

func isKey(value string) bool {
	raw, err := hex.DecodeString(value)
	return err == nil && len(raw) == 32 && strings.ToLower(value) == value
}

const maxNameLength = 100

func (r *Registry) add(device Device, at string, recovered bool) error {
	name := strings.TrimSpace(device.Name)
	switch {
	case !isKey(device.Key) || device.Key == r.hub:
		return fmt.Errorf("the device has no key of its own")
	case r.member(device.Key) >= 0:
		return fmt.Errorf("this device key has already been registered")
	case name == "" || name != device.Name || len(name) > maxNameLength:
		return fmt.Errorf("the device needs a name of at most %d bytes", maxNameLength)
	}
	switch device.Role {
	case RoleGUI:
		if device.SealKey != "" || device.With != "" {
			return fmt.Errorf("a GUI has neither a seal key nor a companion")
		}
	case RoleNode:
		if !isKey(device.SealKey) {
			return fmt.Errorf("a node needs a seal key")
		}
		if device.With != "" && !r.IsGUI(device.With) {
			return fmt.Errorf("a node's companion must be a registered GUI")
		}
		if _, taken := r.Node(device.Name); taken {
			return fmt.Errorf("%s という名前のノードはすでに登録されています。古い登録を取り消すか、POD_HARNESS_NODE_ID で別の名前を付けてください", device.Name)
		}
	default:
		return fmt.Errorf("unknown device role %q", device.Role)
	}
	r.members = append(r.members, Member{Device: device, AddedAt: at, Recovered: recovered})
	return nil
}

func (r *Registry) revoke(keys []string) error {
	for _, key := range keys {
		if _, ok := r.Active(key); !ok {
			return fmt.Errorf("the device to revoke is not registered")
		}
		r.members[r.member(key)].Revoked = true
	}
	if !slices.ContainsFunc(r.members, func(m Member) bool { return m.Role == RoleGUI && !m.Revoked }) {
		return fmt.Errorf("最後の GUI は取り消せません")
	}
	return nil
}

func (r *Registry) setCodes(set CodeSet) error {
	if len(set.Salt) != saltBytes || len(set.Codes) != CodeCount {
		return fmt.Errorf("the backup codes are incomplete")
	}
	for index, code := range set.Codes {
		if err := verify(code.Key, codePurpose, codeTeam(r.hub, r.Founder()), code.Signature); err != nil {
			return fmt.Errorf("backup code %d: %w", index, err)
		}
		if slices.ContainsFunc(set.Codes[:index], func(other Code) bool { return other.Key == code.Key }) {
			return fmt.Errorf("backup code %d is repeated", index)
		}
	}
	r.codes, r.used = set, nil
	return nil
}

func (r *Registry) next() entry {
	return entry{Seq: len(r.log), Prev: r.log[len(r.log)-1].Digest(), At: now()}
}

func now() string { return time.Now().UTC().Format(time.RFC3339) }

// Found makes the first entry: the GUI that sets a Hub up and its backup codes.
func Found(key *Key, name, hub string, codes CodeSet) (Signed, error) {
	return key.Sign(entryPurpose, entry{At: now(), Hub: hub, Add: &Device{Key: key.ID(), Role: RoleGUI, Name: name}, Codes: &codes})
}

func (r *Registry) SignAdd(key *Key, device Device) (Signed, error) {
	e := r.next()
	e.Add = &device
	return key.Sign(entryPurpose, e)
}

func (r *Registry) SignRevoke(key *Key, keys []string) (Signed, error) {
	e := r.next()
	e.Revoke = keys
	return key.Sign(entryPurpose, e)
}

func (r *Registry) SignCodes(key *Key, codes CodeSet) (Signed, error) {
	e := r.next()
	e.Codes = &codes
	return key.Sign(entryPurpose, e)
}
