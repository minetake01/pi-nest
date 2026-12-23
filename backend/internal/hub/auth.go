package hub

import (
	"crypto/sha256"
	"crypto/subtle"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/minetake01/pi-nest/backend/internal/domain"
)

const (
	scopeRead  = "hub:read"
	scopeWrite = "hub:write"
	scopeNode  = "hub:node"
	scopeUI    = "hub:ui"
)

var (
	anyone      = []string{scopeRead, scopeWrite, scopeNode, scopeUI}
	eventReader = []string{scopeRead, scopeNode, scopeUI}
	eventWriter = []string{scopeWrite, scopeNode}
	uiReader    = []string{scopeUI, scopeRead}
	uiOnly      = []string{scopeUI}
	nodeOnly    = []string{scopeNode}
)

type Token struct {
	Token   string   `json:"token"`
	Subject string   `json:"subject"`
	Scopes  []string `json:"scopes"`
	// NodeID binds the credential to one node identity.
	NodeID string `json:"node_id"`
}

type principal struct {
	scopes []string
	nodeID string
}

func (p principal) require(scopes []string) error {
	for _, scope := range scopes {
		if slices.Contains(p.scopes, scope) {
			return nil
		}
	}
	return domain.MissingScope(scopes)
}

type storedToken struct {
	digest    [sha256.Size]byte
	principal principal
}

type verifier struct{ tokens []storedToken }

func newVerifier(tokens []Token) (*verifier, error) {
	if len(tokens) == 0 {
		return nil, fmt.Errorf("at least one bearer token is required")
	}
	v := &verifier{}
	for _, token := range tokens {
		if token.Token == "" || strings.ContainsAny(token.Token, " \t\r\n") {
			return nil, fmt.Errorf("the bearer token of subject %q must not be empty or contain whitespace", token.Subject)
		}
		if strings.TrimSpace(token.Subject) == "" {
			return nil, fmt.Errorf("a bearer token has no subject")
		}
		digest := sha256.Sum256([]byte(token.Token))
		for _, stored := range v.tokens {
			if stored.digest == digest {
				return nil, fmt.Errorf("duplicate bearer token for subject %s", token.Subject)
			}
		}
		v.tokens = append(v.tokens, storedToken{digest: digest, principal: principal{scopes: token.Scopes, nodeID: token.NodeID}})
	}
	return v, nil
}

var bearer = regexp.MustCompile(`(?i)^Bearer[ \t]+(\S+)$`)

// authenticate compares every stored digest in constant time, so timing does
// not reveal which tokens exist.
func (v *verifier) authenticate(header string) (principal, error) {
	match := bearer.FindStringSubmatch(strings.TrimSpace(header))
	if match == nil {
		return principal{}, domain.Unauthorized("Missing or malformed bearer token")
	}
	presented := sha256.Sum256([]byte(match[1]))
	var found *principal
	for index := range v.tokens {
		if subtle.ConstantTimeCompare(v.tokens[index].digest[:], presented[:]) == 1 {
			found = &v.tokens[index].principal
		}
	}
	if found == nil {
		return principal{}, domain.Unauthorized("Bearer token is not recognized")
	}
	return *found, nil
}
