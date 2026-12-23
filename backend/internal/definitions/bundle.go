package definitions

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/minetake01/pi-nest/backend/internal/trust"
)

const (
	KindSkill = "skill"
	KindMCP   = "mcp"

	purpose      = "definitions"
	maxFileBytes = 4 << 20
)

// Manifest names every definition by digest. It is signed as a whole and
// numbered, so whoever stores it can neither alter, add, drop nor bring back
// one of them unnoticed.
type Manifest struct {
	Version   int    `json:"version"`
	UpdatedAt string `json:"updated_at"`
	Items     []Item `json:"items"`
}

type Item struct {
	Kind   string `json:"kind"`
	ID     string `json:"id"`
	Digest string `json:"digest"`
}

// Bundle is a signed manifest with the definitions as text, by digest. Its
// Manifest is nil until something is defined.
type Bundle struct {
	Manifest *trust.Signed     `json:"manifest"`
	Items    map[string]string `json:"items"`
}

func digest(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

// Open returns the manifest if a registered GUI signed it and every item is
// there and unaltered.
func (b Bundle) Open(registry *trust.Registry) (Manifest, error) {
	var manifest Manifest
	if b.Manifest == nil {
		return manifest, nil
	}
	if err := b.Manifest.Open(purpose, &manifest); err != nil {
		return manifest, err
	}
	if !registry.IsGUI(b.Manifest.Signer) {
		return manifest, fmt.Errorf("スキルと MCP の定義に署名した GUI は登録されていません")
	}
	for _, item := range manifest.Items {
		if text, ok := b.Items[item.Digest]; !ok || digest(text) != item.Digest {
			return manifest, fmt.Errorf("the definition %s is missing or altered", item.ID)
		}
	}
	return manifest, nil
}

// Seen identifies this set, so that a device notices an older one.
func (b Bundle) Seen(manifest Manifest) trust.Seen {
	if b.Manifest == nil {
		return trust.Seen{}
	}
	return trust.Seen{Version: manifest.Version, Digest: b.Manifest.Digest()}
}

// Apply returns the bundle after an update that carries only the new items.
func (b Bundle) Apply(update Bundle, registry *trust.Registry) (Bundle, error) {
	current := Manifest{}
	if b.Manifest != nil {
		if err := json.Unmarshal([]byte(b.Manifest.Payload), &current); err != nil {
			return b, err
		}
	}
	if update.Manifest == nil {
		return b, fmt.Errorf("the update has no manifest")
	}
	var wanted Manifest
	if err := json.Unmarshal([]byte(update.Manifest.Payload), &wanted); err != nil {
		return b, err
	}
	next := Bundle{Manifest: update.Manifest, Items: map[string]string{}}
	for _, item := range wanted.Items {
		text, ok := update.Items[item.Digest]
		if !ok {
			text = b.Items[item.Digest]
		}
		next.Items[item.Digest] = text
	}
	if _, err := next.Open(registry); err != nil {
		return b, err
	}
	if wanted.Version != current.Version+1 {
		return b, fmt.Errorf("ほかの GUI が先に定義を変更しました。もう一度操作してください")
	}
	return next, nil
}

// Skills and Servers read the items of an opened bundle.
func (b Bundle) Skills(manifest Manifest) ([]Skill, error) {
	return items[Skill](b, manifest, KindSkill)
}
func (b Bundle) Servers(manifest Manifest) ([]McpServer, error) {
	return items[McpServer](b, manifest, KindMCP)
}

func items[T any](b Bundle, manifest Manifest, kind string) ([]T, error) {
	result := []T{}
	for _, item := range manifest.Items {
		if item.Kind != kind {
			continue
		}
		var value T
		if err := json.Unmarshal([]byte(b.Items[item.Digest]), &value); err != nil {
			return nil, fmt.Errorf("parse definition %s: %w", item.ID, err)
		}
		result = append(result, value)
	}
	return result, nil
}

func (m Manifest) sign(key *trust.Key, items []Item, texts map[string]string) (Bundle, error) {
	signed, err := key.Sign(purpose, Manifest{
		Version: m.Version + 1, UpdatedAt: time.Now().UTC().Format(time.RFC3339), Items: items,
	})
	return Bundle{Manifest: &signed, Items: texts}, err
}

// Resign keeps the definitions valid when the GUI that signed them is revoked.
func (m Manifest) Resign(key *trust.Key) (Bundle, error) { return m.sign(key, m.Items, nil) }

func (m Manifest) without(kind, id string) []Item {
	return slices.DeleteFunc(slices.Clone(m.Items), func(item Item) bool { return item.Kind == kind && item.ID == id })
}

func (m Manifest) Delete(key *trust.Key, kind, id string) (Bundle, error) {
	items := m.without(kind, id)
	if len(items) == len(m.Items) {
		return Bundle{}, fmt.Errorf("%s はもうありません", id)
	}
	return m.sign(key, items, nil)
}

// Put signs a manifest in which the definition stands in for an earlier one of
// the same id. The definition is checked first.
func (b Bundle) Put(key *trust.Key, manifest Manifest, kind, id string, raw json.RawMessage) (Bundle, error) {
	version := 1
	var value any
	switch kind {
	case KindSkill:
		old, err := b.Skills(manifest)
		if err != nil {
			return Bundle{}, err
		}
		for _, item := range old {
			if item.ID == id {
				version = item.Version + 1
			}
		}
		var skill Skill
		if err := json.Unmarshal(raw, &skill); err != nil {
			return Bundle{}, fmt.Errorf("invalid skill: %w", err)
		}
		skill.ID, skill.Version = id, version
		if err := skill.check(); err != nil {
			return Bundle{}, err
		}
		value = skill
	case KindMCP:
		old, err := b.Servers(manifest)
		if err != nil {
			return Bundle{}, err
		}
		for _, item := range old {
			if item.ID == id {
				version = item.Version + 1
			}
		}
		var server McpServer
		if err := json.Unmarshal(raw, &server); err != nil {
			return Bundle{}, fmt.Errorf("invalid MCP server: %w", err)
		}
		server.ID, server.Version = id, version
		if server.Name == "" {
			server.Name = id
		}
		if err := server.check(); err != nil {
			return Bundle{}, err
		}
		value = server
	default:
		return Bundle{}, fmt.Errorf("unknown definition kind %q", kind)
	}
	data, err := json.Marshal(value)
	if err != nil {
		return Bundle{}, err
	}
	text := string(data)
	items := append(manifest.without(kind, id), Item{Kind: kind, ID: id, Digest: digest(text)})
	return manifest.sign(key, items, map[string]string{digest(text): text})
}

var idPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

func checkDefinition(id string, files []File) error {
	if !idPattern.MatchString(id) {
		return fmt.Errorf("ID には英数字と . _ - だけを使えます（64 文字まで）")
	}
	for _, file := range files {
		if _, err := safeJoin(".", file.Path); err != nil || file.Path == "" {
			return fmt.Errorf("definition file escapes its folder: %q", file.Path)
		}
		data, err := base64.StdEncoding.DecodeString(file.ContentBase64)
		if err != nil {
			return fmt.Errorf("decode %s: %w", file.Path, err)
		}
		if len(data) > maxFileBytes {
			return fmt.Errorf("%s が 4MB を超えています", file.Path)
		}
	}
	return nil
}

func (s Skill) check() error {
	if s.Name == "" {
		return fmt.Errorf("the skill has no name")
	}
	switch s.Source {
	case "folder":
	case "command":
		if s.InstallCommand == nil || strings.TrimSpace(*s.InstallCommand) == "" {
			return fmt.Errorf("a command-installed skill needs a command")
		}
	default:
		return fmt.Errorf("unknown skill source %q", s.Source)
	}
	return checkDefinition(s.ID, s.Files)
}

func (s McpServer) check() error {
	if len(s.Command) == 0 && (s.URL == nil || *s.URL == "") {
		return fmt.Errorf("MCP サーバーにはコマンドか URL が必要です")
	}
	return checkDefinition(s.ID, s.Files)
}
