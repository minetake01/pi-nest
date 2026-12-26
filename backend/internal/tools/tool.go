package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/minetake01/pi-nest/backend/internal/approval"
	"github.com/minetake01/pi-nest/backend/internal/model"
)

type Result struct {
	Text    string
	Images  []model.Image
	IsError bool
}

type Environment struct {
	Cwd       string
	ReadState *ReadState
	ProjectID *string
}

type Tool interface {
	Name() string
	Definition() model.ToolDefinition
	Execute(ctx context.Context, args json.RawMessage, env *Environment) (Result, error)
}

type ApprovalCandidate interface {
	ApprovalRequest(call model.ToolCall) (approval.Request, bool)
}

// ConcurrencySafe is the promise that one call of a tool may run beside its
// siblings. The promise is drawn from the call's own arguments alone: a call
// whose safety depends on another call cannot make it.
type ConcurrencySafe interface {
	// ConcurrencySafe says whether this call may run beside its siblings. It
	// answers from the arguments alone and says false when unsure.
	ConcurrencySafe(args json.RawMessage) bool
}

type Registry struct {
	mu    sync.RWMutex
	tools map[string]Tool
	order []string
}

func NewRegistry(tools ...Tool) *Registry {
	registry := &Registry{tools: make(map[string]Tool, len(tools))}
	for _, tool := range tools {
		registry.tools[tool.Name()] = tool
		registry.order = append(registry.order, tool.Name())
	}
	return registry
}

func (r *Registry) Definitions() []model.ToolDefinition {
	r.mu.RLock()
	defer r.mu.RUnlock()
	definitions := make([]model.ToolDefinition, 0, len(r.order))
	for _, name := range r.order {
		definitions = append(definitions, r.tools[name].Definition())
	}
	return definitions
}

func (r *Registry) Get(name string) (Tool, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	tool, ok := r.tools[name]
	return tool, ok
}

// Register adds or replaces a tool. Hub-distributed MCP tools arrive after the
// node has started, so the registry has to be safe to extend at runtime.
func (r *Registry) Register(tool Tool) {
	if tool == nil || tool.Name() == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.tools[tool.Name()]; !exists {
		r.order = append(r.order, tool.Name())
	}
	r.tools[tool.Name()] = tool
}

func (r *Registry) Remove(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.tools[name]; !exists {
		return
	}
	delete(r.tools, name)
	for index, existing := range r.order {
		if existing == name {
			r.order = append(r.order[:index], r.order[index+1:]...)
			break
		}
	}
}

func (r *Registry) Names() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return append([]string(nil), r.order...)
}

// ConcurrencySafe reports whether the tool promised that this call may run
// beside its siblings. A tool that makes no promise, and a tool the registry
// does not know, runs alone.
func (r *Registry) ConcurrencySafe(name string, args json.RawMessage) bool {
	r.mu.RLock()
	tool, ok := r.tools[name]
	r.mu.RUnlock()
	if !ok {
		return false
	}
	promise, ok := tool.(ConcurrencySafe)
	if !ok {
		return false
	}
	return promise.ConcurrencySafe(args)
}

func (r *Registry) Execute(ctx context.Context, call model.ToolCall, env *Environment) (Result, error) {
	r.mu.RLock()
	tool, ok := r.tools[call.Name]
	r.mu.RUnlock()
	if !ok {
		return Result{Text: fmt.Sprintf("Unknown tool: %s", call.Name), IsError: true}, nil
	}
	if env == nil {
		return Result{}, fmt.Errorf("tool environment is required")
	}
	if env.ReadState == nil {
		env.ReadState = NewReadState()
	}
	return tool.Execute(ctx, call.Arguments, env)
}

type ReadRecord struct {
	Hash [32]byte `json:"hash"`
	Size int64    `json:"size"`
}

// ReadState remembers what the agent has actually read in this session. It is
// the guard behind read-before-write and detects files changed since the read.
type ReadState struct {
	mu    sync.Mutex
	files map[string]ReadRecord
}

func NewReadState() *ReadState {
	return &ReadState{files: make(map[string]ReadRecord)}
}

func (s *ReadState) MarkRead(path string, content []byte) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.files[stateKey(path)] = ReadRecord{Hash: sha256Sum(content), Size: int64(len(content))}
}

func (s *ReadState) Check(path string, current []byte, operation string) error {
	if s == nil {
		return fmt.Errorf("file has not been read in this session. Read it first before %s: %s", operation, path)
	}
	s.mu.Lock()
	record, ok := s.files[stateKey(path)]
	s.mu.Unlock()
	if !ok {
		return fmt.Errorf("file has not been read in this session. Read it first before %s: %s", operation, path)
	}
	if record.Hash != sha256Sum(current) || record.Size != int64(len(current)) {
		return fmt.Errorf("file changed since it was last read. Read it again before %s: %s", operation, path)
	}
	return nil
}

func (s *ReadState) Records() map[string]ReadRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	result := make(map[string]ReadRecord, len(s.files))
	for path, record := range s.files {
		result[path] = record
	}
	return result
}

func NewReadStateFromRecords(records map[string]ReadRecord) *ReadState {
	state := &ReadState{files: make(map[string]ReadRecord, len(records))}
	for path, record := range records {
		state.files[path] = record
	}
	return state
}

func stateKey(path string) string {
	key := filepath.Clean(path)
	if runtime.GOOS == "windows" {
		key = strings.ToLower(key)
	}
	return key
}

func sha256Sum(content []byte) [32]byte {
	return sha256Bytes(content)
}

func resolvePath(cwd, path string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", fmt.Errorf("path is required")
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(cwd, path)
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve path %q: %w", path, err)
	}
	return filepath.Clean(absolute), nil
}

func fileExists(path string) (bool, error) {
	_, err := os.Stat(path)
	if err == nil {
		return true, nil
	}
	if os.IsNotExist(err) {
		return false, nil
	}
	return false, err
}
