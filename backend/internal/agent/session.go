package agent

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/minetake01/pi-nest/backend/internal/model"
	"github.com/minetake01/pi-nest/backend/internal/packed"
	"github.com/minetake01/pi-nest/backend/internal/snapshot"
	"github.com/minetake01/pi-nest/backend/internal/tools"
)

type Session struct {
	SessionID     string          `json:"session_id"`
	NodeID        string          `json:"node_id"`
	ProjectID     *string         `json:"project_id,omitempty"`
	Cwd           string          `json:"cwd"`
	Model         model.Reference `json:"model"`
	ThinkingLevel string          `json:"thinking_level,omitempty"`
	Messages      []model.Message `json:"messages"`
	ContextStart  int             `json:"context_start,omitempty"`
	// MeasuredTokens is the context size the provider reported when the session
	// had MeasuredMessages messages.
	MeasuredTokens   int                         `json:"measured_tokens,omitempty"`
	MeasuredMessages int                         `json:"measured_messages,omitempty"`
	Status           string                      `json:"status"`
	Turn             int                         `json:"turn"`
	Reads            map[string]tools.ReadRecord `json:"reads,omitempty"`
	CreatedAt        time.Time                   `json:"created_at"`
	UpdatedAt        time.Time                   `json:"updated_at"`
}

func NewSession(sessionID, nodeID, cwd string, projectID *string, reference model.Reference) *Session {
	now := time.Now().UTC()
	return &Session{
		SessionID: sessionID,
		NodeID:    nodeID,
		ProjectID: projectID,
		Cwd:       cwd,
		Model:     reference,
		Status:    "idle",
		Reads:     map[string]tools.ReadRecord{},
		CreatedAt: now,
		UpdatedAt: now,
	}
}

type SnapshotRecord struct {
	Time      time.Time       `json:"time"`
	SessionID string          `json:"session_id"`
	Turn      int             `json:"turn"`
	Kind      string          `json:"kind"`
	Digest    snapshot.Digest `json:"digest"`
}

type SessionStore struct {
	root string
	mu   sync.Mutex
}

func OpenSessionStore(root string) (*SessionStore, error) {
	if strings.TrimSpace(root) == "" {
		return nil, fmt.Errorf("session root is required")
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, fmt.Errorf("create session root: %w", err)
	}
	return &SessionStore{root: root}, nil
}

func (s *SessionStore) Save(session *Session) error {
	if session == nil {
		return fmt.Errorf("session is required")
	}
	if err := validateSessionID(session.SessionID); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if session.Reads == nil {
		session.Reads = map[string]tools.ReadRecord{}
	}
	data, err := json.Marshal(session)
	if err != nil {
		return fmt.Errorf("encode session: %w", err)
	}
	if data, err = packed.PackFast(data); err != nil {
		return fmt.Errorf("compress session: %w", err)
	}
	path := s.sessionPath(session.SessionID)
	temp, err := os.CreateTemp(s.root, "session-*.tmp")
	if err != nil {
		return fmt.Errorf("create session temporary file: %w", err)
	}
	tempPath := temp.Name()
	defer os.Remove(tempPath)
	if err := temp.Chmod(0o600); err != nil {
		_ = temp.Close()
		return fmt.Errorf("set session permissions: %w", err)
	}
	if _, err := temp.Write(data); err != nil {
		_ = temp.Close()
		return fmt.Errorf("write session: %w", err)
	}
	if err := temp.Close(); err != nil {
		return fmt.Errorf("close session: %w", err)
	}
	if err := os.Rename(tempPath, path); err != nil {
		return fmt.Errorf("replace session: %w", err)
	}
	return nil
}

func (s *SessionStore) Load(sessionID string) (*Session, error) {
	if err := validateSessionID(sessionID); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(s.sessionPath(sessionID))
	if err != nil {
		return nil, err
	}
	if data, err = packed.Unpack(data); err != nil {
		return nil, fmt.Errorf("decompress session %s: %w", sessionID, err)
	}
	var session Session
	if err := json.Unmarshal(data, &session); err != nil {
		return nil, fmt.Errorf("parse session %s: %w", sessionID, err)
	}
	if session.Reads == nil {
		session.Reads = map[string]tools.ReadRecord{}
	}
	return &session, nil
}

func (s *SessionStore) AppendSnapshot(record SnapshotRecord) error {
	if err := validateSessionID(record.SessionID); err != nil {
		return err
	}
	data, err := json.Marshal(record)
	if err != nil {
		return fmt.Errorf("encode snapshot record: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	file, err := os.OpenFile(s.snapshotLogPath(record.SessionID), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("open snapshot log: %w", err)
	}
	defer file.Close()
	if _, err := file.Write(append(data, '\n')); err != nil {
		return fmt.Errorf("append snapshot record: %w", err)
	}
	return nil
}

func (s *SessionStore) ReadSnapshots(sessionID string) ([]SnapshotRecord, error) {
	if err := validateSessionID(sessionID); err != nil {
		return nil, err
	}
	file, err := os.Open(s.snapshotLogPath(sessionID))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	records := make([]SnapshotRecord, 0)
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	for scanner.Scan() {
		var record SnapshotRecord
		if err := json.Unmarshal(scanner.Bytes(), &record); err != nil {
			return nil, fmt.Errorf("parse snapshot log: %w", err)
		}
		records = append(records, record)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return records, nil
}

func (s *SessionStore) sessionPath(sessionID string) string {
	return filepath.Join(s.root, sessionID+".json.gz")
}

func (s *SessionStore) snapshotLogPath(sessionID string) string {
	return filepath.Join(s.root, sessionID+".snapshots.jsonl")
}

func validateSessionID(sessionID string) error {
	if strings.TrimSpace(sessionID) == "" {
		return fmt.Errorf("session id is required")
	}
	if filepath.Base(sessionID) != sessionID || strings.ContainsAny(sessionID, `/\`) {
		return fmt.Errorf("invalid session id %q", sessionID)
	}
	return nil
}
