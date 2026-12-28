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
	"github.com/minetake01/pi-nest/backend/internal/tools"
)

// Session is one conversation's state. The messages are the record of what
// was said and done; they only ever grow, so the store keeps them as an
// append-only journal, and the rest - the model, the reading record, the
// counters - as a small file that is rewritten whole.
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
	MeasuredTokens   int    `json:"measured_tokens,omitempty"`
	MeasuredMessages int    `json:"measured_messages,omitempty"`
	Status           string `json:"status"`
	// Turn counts what the person asked for, not the model calls it took.
	Turn      int                         `json:"turn"`
	Reads     map[string]tools.ReadRecord `json:"reads,omitempty"`
	CreatedAt time.Time                   `json:"created_at"`
	UpdatedAt time.Time                   `json:"updated_at"`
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

type SessionStore struct {
	root string
	mu   sync.Mutex
	// written says how many of a session's messages the journal already
	// holds. The messages only grow, so saving means appending the new ones.
	written map[string]int
}

func OpenSessionStore(root string) (*SessionStore, error) {
	if strings.TrimSpace(root) == "" {
		return nil, fmt.Errorf("session root is required")
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, fmt.Errorf("create session root: %w", err)
	}
	return &SessionStore{root: root, written: map[string]int{}}, nil
}

// Save writes the session's state: the small file whole, the messages as the
// lines the journal does not have yet.
func (s *SessionStore) Save(session *Session) error {
	if session == nil {
		return fmt.Errorf("session is required")
	}
	if err := validateSessionID(session.SessionID); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saveLocked(session)
}

// saveLocked is Save for a store that is already locked. A session read out
// of the old whole-file form is stored through it too, while its lock is
// still held. The state file carries no messages: they live in the journal.
func (s *SessionStore) saveLocked(session *Session) error {
	if session.Reads == nil {
		session.Reads = map[string]tools.ReadRecord{}
	}
	messages := session.Messages
	session.Messages = nil
	state, err := json.Marshal(session)
	session.Messages = messages
	if err != nil {
		return fmt.Errorf("encode session: %w", err)
	}
	path := s.statePath(session.SessionID)
	temp, err := os.CreateTemp(s.root, "state-*.tmp")
	if err != nil {
		return fmt.Errorf("create session temporary file: %w", err)
	}
	tempPath := temp.Name()
	defer os.Remove(tempPath)
	if err := temp.Chmod(0o600); err != nil {
		_ = temp.Close()
		return fmt.Errorf("set session permissions: %w", err)
	}
	if _, err := temp.Write(state); err != nil {
		_ = temp.Close()
		return fmt.Errorf("write session: %w", err)
	}
	if err := temp.Close(); err != nil {
		return fmt.Errorf("close session: %w", err)
	}
	if err := os.Rename(tempPath, path); err != nil {
		return fmt.Errorf("replace session: %w", err)
	}

	journal, written, err := s.openJournal(session.SessionID)
	if err != nil {
		return err
	}
	defer journal.Close()
	for index := written; index < len(session.Messages); index++ {
		line, err := json.Marshal(session.Messages[index])
		if err != nil {
			return fmt.Errorf("encode message %d: %w", index, err)
		}
		if _, err := journal.Write(append(line, '\n')); err != nil {
			return fmt.Errorf("append message %d: %w", index, err)
		}
	}
	if err := journal.Sync(); err != nil {
		return fmt.Errorf("sync the message journal: %w", err)
	}
	s.written[session.SessionID] = len(session.Messages)
	return nil
}

// openJournal opens the message journal for appending and says how many
// lines it already holds.
func (s *SessionStore) openJournal(sessionID string) (*os.File, int, error) {
	path := s.journalPath(sessionID)
	count, err := countLines(path)
	if err != nil {
		return nil, 0, err
	}
	journal, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, 0, fmt.Errorf("open the message journal: %w", err)
	}
	return journal, count, nil
}

// countLines reads the journal and drops a torn tail: a line the node did
// not finish writing is not a message, and the next save writes it again.
func countLines(path string) (int, error) {
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("open the message journal: %w", err)
	}
	defer file.Close()
	count, offset, torn := 0, int64(0), false
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		var message model.Message
		if err := json.Unmarshal(line, &message); err != nil {
			torn = true
			break
		}
		count++
		offset += int64(len(line) + 1)
	}
	if err := scanner.Err(); err != nil {
		return 0, fmt.Errorf("read the message journal: %w", err)
	}
	if torn {
		if err := os.Truncate(path, offset); err != nil {
			return 0, fmt.Errorf("drop the torn tail of the message journal: %w", err)
		}
	}
	return count, nil
}

// Load reads the session back: the small state file and the journal's lines.
// A session still kept in the old whole-file form is read once and written
// into the new form, because its history is worth keeping and the store has
// one form after this.
func (s *SessionStore) Load(sessionID string) (*Session, error) {
	if err := validateSessionID(sessionID); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	session, err := loadState(filepath.Join(s.root, sessionID+".json"))
	if errors.Is(err, os.ErrNotExist) {
		if legacy, legacyErr := s.loadLegacy(sessionID); legacyErr == nil {
			session = legacy
		} else {
			return nil, legacyErr
		}
	} else if err != nil {
		return nil, err
	}
	// The journal's torn tail goes before the read, so the line the node did
	// not finish is written again by the next save.
	if _, err := countLines(s.journalPath(sessionID)); err != nil {
		return nil, err
	}
	journal, err := os.Open(s.journalPath(sessionID))
	if errors.Is(err, os.ErrNotExist) {
		session.Messages = nil
		s.written[sessionID] = 0
		return session, nil
	}
	if err != nil {
		return nil, fmt.Errorf("open the message journal: %w", err)
	}
	defer journal.Close()
	messages := make([]model.Message, 0)
	scanner := bufio.NewScanner(journal)
	scanner.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for scanner.Scan() {
		if len(scanner.Bytes()) == 0 {
			continue
		}
		var message model.Message
		if err := json.Unmarshal(scanner.Bytes(), &message); err != nil {
			return nil, fmt.Errorf("parse the message journal: %w", err)
		}
		messages = append(messages, message)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read the message journal: %w", err)
	}
	session.Messages = messages
	if session.Reads == nil {
		session.Reads = map[string]tools.ReadRecord{}
	}
	s.written[sessionID] = len(messages)
	return session, nil
}

// loadLegacy reads a session kept as one compressed file, the way stores
// before the journal kept them, and saves it into the new form.
func (s *SessionStore) loadLegacy(sessionID string) (*Session, error) {
	data, err := os.ReadFile(s.legacyPath(sessionID))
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
	// The messages go into the journal now, so the next read finds them
	// there; the state file keeps none of them.
	if err := s.saveLocked(&session); err != nil {
		return nil, err
	}
	os.Remove(s.legacyPath(sessionID))
	return &session, nil
}

func (s *SessionStore) AppendContext(sessionID string, records ...ContextRecord) error {
	if err := validateSessionID(sessionID); err != nil {
		return err
	}
	var lines []byte
	for _, record := range records {
		data, err := json.Marshal(record)
		if err != nil {
			return fmt.Errorf("encode context record: %w", err)
		}
		lines = append(append(lines, data...), '\n')
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	file, err := os.OpenFile(s.contextLogPath(sessionID), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("open context log: %w", err)
	}
	defer file.Close()
	if _, err := file.Write(lines); err != nil {
		return fmt.Errorf("append context records: %w", err)
	}
	return nil
}

func (s *SessionStore) ReadContext(sessionID string) ([]ContextRecord, error) {
	if err := validateSessionID(sessionID); err != nil {
		return nil, err
	}
	records := make([]ContextRecord, 0)
	file, err := os.Open(s.contextLogPath(sessionID))
	if errors.Is(err, os.ErrNotExist) {
		return records, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		var record ContextRecord
		if err := json.Unmarshal(scanner.Bytes(), &record); err != nil {
			return nil, fmt.Errorf("parse context log: %w", err)
		}
		records = append(records, record)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read context log: %w", err)
	}
	return records, nil
}

// IDs lists the stored sessions.
func (s *SessionStore) IDs() ([]string, error) {
	entries, err := os.ReadDir(s.root)
	if err != nil {
		return nil, fmt.Errorf("list sessions: %w", err)
	}
	ids := []string{}
	for _, entry := range entries {
		id, isState := strings.CutSuffix(strings.TrimSuffix(entry.Name(), ".gz"), ".json")
		if isState {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

// Remove deletes everything stored of a session. The state goes last, so that
// a removal that was interrupted can be repeated.
func (s *SessionStore) Remove(sessionID string) error {
	if err := validateSessionID(sessionID); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, path := range []string{s.contextLogPath(sessionID), s.journalPath(sessionID), s.legacyPath(sessionID), s.statePath(sessionID)} {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove session: %w", err)
		}
	}
	delete(s.written, sessionID)
	return nil
}

func (s *SessionStore) statePath(sessionID string) string {
	return filepath.Join(s.root, sessionID+".json")
}

func (s *SessionStore) journalPath(sessionID string) string {
	return filepath.Join(s.root, sessionID+".messages.jsonl")
}

func (s *SessionStore) legacyPath(sessionID string) string {
	return filepath.Join(s.root, sessionID+".json.gz")
}

func (s *SessionStore) contextLogPath(sessionID string) string {
	return filepath.Join(s.root, sessionID+".context.jsonl")
}

func loadState(path string) (*Session, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var session Session
	if err := json.Unmarshal(data, &session); err != nil {
		return nil, fmt.Errorf("parse session: %w", err)
	}
	return &session, nil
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
