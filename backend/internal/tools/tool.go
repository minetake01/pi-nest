package tools

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/minetake01/pod-harness/backend/internal/approval"
	"github.com/minetake01/pod-harness/backend/internal/model"
	"github.com/minetake01/pod-harness/backend/internal/spill"
)

// MaxResultLines and MaxResultBytes are how much text one call returns at most. A
// tool that can say how to get at the rest cuts its own result; the results of all
// others are cut for them.
const (
	MaxResultLines = 2000
	MaxResultBytes = 50 * 1024
)

type Result struct {
	Text string
	// Images are as the tool got them; the registry makes them fit for a model.
	Images  []model.Image
	IsError bool
	// Outcome says how the call came to its end, for whoever wants the facts
	// apart from the words. nil says nothing beyond the text is known.
	Outcome *Outcome
	// fitted says that the images are ones every provider takes.
	fitted bool
}

// How a call came to its end. The kinds are one first cause each: a command
// that timed out and was then killed reports the timeout, not the kill.
const (
	OutcomeCompleted OutcomeKind = "completed"
	OutcomeTimedOut  OutcomeKind = "timed_out"
	OutcomeAborted   OutcomeKind = "aborted"
	OutcomeFailed    OutcomeKind = "failed"
)

type OutcomeKind string

type Outcome struct {
	Kind OutcomeKind
	// ExitCode is what the command exited with, when one was reported.
	ExitCode *int
	// Signal is the signal that ended the command, when one was.
	Signal string
}

type Environment struct {
	Cwd       string
	ReadState *ReadState
	ProjectID *string
	// SessionID names the conversation the call belongs to, and CallID the call.
	SessionID string
	CallID    string
	// Spills keeps oversized output on disk. nil says the node keeps none.
	Spills *spill.Store
	// Jobs answers for the commands that outlived their calls. nil says a
	// timed-out command is killed instead of left running.
	Jobs BackgroundJobs
	// Output shows people what a command writes while it runs. nil shows it to
	// nobody.
	Output LiveOutput
	// Ready has the shells that wait for a command. nil says that every call starts
	// its own.
	Ready *ReadyShells
}

// LiveOutput shows people what a command writes while it runs.
type LiveOutput interface {
	// Watch follows the file the command of a call writes to, until stop is
	// called, once. The file is not open any more when stop returns.
	Watch(sessionID, callID, path string) (stop func())
}

// BackgroundJobs answers for the commands that outlived their calls.
type BackgroundJobs interface {
	// Promote hands a running command over to the background and names the
	// job it became. callID names the call that started it, and started is when
	// the command began. done is the caller's one and only wait for the command:
	// a process can be waited for once, and the caller already does. unwatch
	// stops whoever follows the output, which the job then does at its end.
	Promote(sessionID, callID, command string, started time.Time, outputPath string, cmd *exec.Cmd, done <-chan error, unwatch func()) (string, error)
	// List says what the node keeps, oldest first.
	List() []JobView
	// Output reads the end of a job's output. The path is where the whole of
	// it is kept. A session that has read a finished job is not told of its
	// end any more.
	Output(sessionID, id string, tail int64) (text, outputPath, status string, err error)
	// Stop ends a job and everything it left running. It says whether the
	// job was still running.
	Stop(sessionID, id string) (stillRunning bool, err error)
}

// JobView says that a job exists, what it runs, and where it stands.
type JobView struct {
	ID      string
	Command string
	Status  string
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

// Preparer is a tool that can get ready for a call before its arguments are
// known. Nothing of the call may happen by it: the call is not approved yet, and
// may never come.
type Preparer interface {
	Prepare(env *Environment)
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

// Prepare lets a tool get ready for a call that the model has begun to write.
func (r *Registry) Prepare(name string, env *Environment) {
	if tool, ok := r.Get(name); ok {
		if preparer, ok := tool.(Preparer); ok {
			preparer.Prepare(env)
		}
	}
}

func (r *Registry) Execute(ctx context.Context, call model.ToolCall, env *Environment) (Result, error) {
	r.mu.RLock()
	tool, ok := r.tools[call.Name]
	r.mu.RUnlock()
	if !ok {
		return Result{Text: fmt.Sprintf("Unknown tool: %s. The tools you can call now are: %s.", call.Name, strings.Join(r.Names(), ", ")), IsError: true}, nil
	}
	if env == nil {
		return Result{}, fmt.Errorf("tool environment is required")
	}
	if env.ReadState == nil {
		env.ReadState = NewReadState()
	}
	result, err := tool.Execute(ctx, call.Arguments, env)
	return result.fit(), err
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
	unread := fmt.Errorf("The file has not been read in this session. Read it first with the read tool before %s it; seeing it through the shell does not count: %s", operation, path)
	if s == nil {
		return unread
	}
	s.mu.Lock()
	record, ok := s.files[stateKey(path)]
	s.mu.Unlock()
	if !ok {
		return unread
	}
	if record.Hash != sha256Sum(current) || record.Size != int64(len(current)) {
		return fmt.Errorf("The file changed since it was last read. Read it again before %s it, and keep the changes you did not make: %s", operation, path)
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
	return sha256.Sum256(content)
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
