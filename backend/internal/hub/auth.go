package hub

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/minetake01/pi-nest/backend/internal/atomicfile"
	"github.com/minetake01/pi-nest/backend/internal/domain"
	"github.com/minetake01/pi-nest/backend/internal/trust"
)

// roleTool is an external program with an access token. It only reads.
const roleTool = "tool"

var (
	anyone  = []string{trust.RoleGUI, trust.RoleNode, roleTool}
	devices = []string{trust.RoleGUI, trust.RoleNode}
	guiOnly = []string{trust.RoleGUI}
	// nodeOnly also covers every record: a GUI has nothing to write, and a tool
	// could put words into the user's mouth.
	nodeOnly = []string{trust.RoleNode}
)

// principal is who makes a request. key is empty for a tool.
type principal struct {
	role, key, nodeID string
}

func (p principal) require(roles []string) error {
	if !slices.Contains(roles, p.role) {
		return domain.Forbidden("This is not available to a " + p.role)
	}
	return nil
}

// device recognizes a registered device by the key its connection proved.
func (h *Hub) device(r *http.Request) (principal, error) {
	key, ok := trust.PeerKey(r.TLS)
	if !ok {
		return principal{}, domain.Unauthorized("A PiNest device has to identify itself")
	}
	registry := h.Devices.Registry()
	if registry == nil {
		return principal{}, domain.Unauthorized("この Hub はまだセットアップされていません")
	}
	member, ok := registry.Active(key)
	if !ok {
		return principal{}, domain.Unauthorized("この機器は Hub に登録されていません")
	}
	who := principal{role: member.Role, key: key}
	if member.Role == trust.RoleNode {
		who.nodeID = member.Name
	}
	return who, nil
}

// accessToken is a stored token. Its value was shown once and is not kept.
type accessToken struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Digest    string    `json:"digest"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

const maxTokenDays = 365

type tokenStore struct {
	path   string
	mu     sync.Mutex
	tokens []accessToken
}

func openTokens(dir string) (*tokenStore, error) {
	store := &tokenStore{path: filepath.Join(dir, "access-tokens.json")}
	raw, err := os.ReadFile(store.path)
	if errors.Is(err, os.ErrNotExist) {
		return store, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read access tokens: %w", err)
	}
	if err := json.Unmarshal(raw, &store.tokens); err != nil {
		return nil, fmt.Errorf("parse %s: %w", store.path, err)
	}
	return store, nil
}

func (s *tokenStore) change(tokens []accessToken) error {
	if err := atomicfile.WriteJSON(s.path, tokens); err != nil {
		return fmt.Errorf("write access tokens: %w", err)
	}
	s.tokens = tokens
	return nil
}

func (s *tokenStore) list() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	result := []map[string]any{}
	for _, token := range s.tokens {
		result = append(result, map[string]any{
			"id": token.ID, "name": token.Name, "created_at": token.CreatedAt, "expires_at": token.ExpiresAt,
			"expired": time.Now().After(token.ExpiresAt),
		})
	}
	return result
}

func digestOf(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func (s *tokenStore) create(name string, days int64) (id, value string, err error) {
	raw := make([]byte, 32)
	_, _ = rand.Read(raw)
	value = "pinest_" + base64.RawURLEncoding.EncodeToString(raw)
	if id, err = domain.NewUUIDv7(); err != nil {
		return "", "", err
	}
	now := time.Now().UTC().Truncate(time.Second)
	s.mu.Lock()
	defer s.mu.Unlock()
	return id, value, s.change(append(slices.Clone(s.tokens), accessToken{
		ID: id, Name: name, Digest: digestOf(value), CreatedAt: now, ExpiresAt: now.AddDate(0, 0, int(days)),
	}))
}

func (s *tokenStore) revoke(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	kept := slices.DeleteFunc(slices.Clone(s.tokens), func(token accessToken) bool { return token.ID == id })
	if len(kept) == len(s.tokens) {
		return domain.Invalid("params.id", "no such access token")
	}
	return s.change(kept)
}

var bearer = regexp.MustCompile(`(?i)^Bearer[ \t]+(\S+)$`)

// authenticate compares every digest in constant time, so timing does not
// reveal which tokens exist.
func (s *tokenStore) authenticate(r *http.Request) (principal, error) {
	match := bearer.FindStringSubmatch(strings.TrimSpace(r.Header.Get("Authorization")))
	if match == nil {
		return principal{}, domain.Unauthorized("Missing or malformed bearer token")
	}
	presented := []byte(digestOf(match[1]))
	s.mu.Lock()
	defer s.mu.Unlock()
	valid := false
	for _, token := range s.tokens {
		if subtle.ConstantTimeCompare([]byte(token.Digest), presented) == 1 {
			valid = time.Now().Before(token.ExpiresAt)
		}
	}
	if !valid {
		return principal{}, domain.Unauthorized("The access token is unknown or expired")
	}
	return principal{role: roleTool}, nil
}

// handleTokens answers the GUI's requests about access tokens.
func (h *Hub) handleTokens(method string, params domain.Object) (result any, ok bool, err error) {
	check := &domain.Check{}
	switch method {
	case "tokens.list":
	case "tokens.create":
		name := check.Prose(domain.Field(params, "name"), "params.name")
		days := check.Integer(domain.Field(params, "days"), "params.days", 1, maxTokenDays)
		if check.Err != nil {
			return nil, true, check.Err
		}
		id, value, err := h.tokens.create(name, days)
		return map[string]any{"id": id, "token": value}, true, err
	case "tokens.revoke":
		id := check.String(domain.Field(params, "id"), "params.id")
		if check.Err != nil {
			return nil, true, check.Err
		}
		if err := h.tokens.revoke(id); err != nil {
			return nil, true, err
		}
	default:
		return nil, false, nil
	}
	return map[string]any{"tokens": h.tokens.list()}, true, nil
}
