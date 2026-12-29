package agent

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/minetake01/pi-nest/backend/internal/atomicfile"
	"github.com/minetake01/pi-nest/backend/internal/model"
	"github.com/minetake01/pi-nest/backend/internal/packed"
	"github.com/minetake01/pi-nest/backend/internal/snapshot"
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
	MeasuredTokens   int `json:"measured_tokens,omitempty"`
	MeasuredMessages int `json:"measured_messages,omitempty"`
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
		Reads:     map[string]tools.ReadRecord{},
		CreatedAt: now,
		UpdatedAt: now,
	}
}

// Said are the texts of the conversation, without what tools and thinking add.
func (s *Session) Said() []string {
	said := []string{}
	for _, message := range s.Messages {
		if message.Role != model.RoleUser && message.Role != model.RoleAssistant {
			continue
		}
		for _, content := range message.Content {
			if content.Type == model.ContentText && content.Text != "" {
				said = append(said, content.Text)
			}
		}
	}
	return said
}

type SessionStore struct {
	root string
	// snapshots holds the images, to which the journal only refers.
	snapshots *snapshot.Store
	mu        sync.Mutex
	// written says how many of a session's messages the journal already
	// holds. The messages only grow, so saving means appending the new ones.
	written map[string]int
}

func OpenSessionStore(root string, snapshots *snapshot.Store) (*SessionStore, error) {
	if strings.TrimSpace(root) == "" {
		return nil, fmt.Errorf("session root is required")
	}
	if snapshots == nil {
		return nil, fmt.Errorf("a snapshot store is required")
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, fmt.Errorf("create session root: %w", err)
	}
	return &SessionStore{root: root, snapshots: snapshots, written: map[string]int{}}, nil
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
	if err := atomicfile.Write(s.statePath(session.SessionID), state, atomicfile.Private); err != nil {
		return fmt.Errorf("write session: %w", err)
	}

	written, known := s.written[session.SessionID]
	if !known {
		messages, err := s.readMessages(session.SessionID)
		if err != nil {
			return err
		}
		written = len(messages)
	}
	if written < len(session.Messages) {
		if err := s.appendMessages(session.SessionID, session.Messages[written:]); err != nil {
			// Part of it may be there: the next save looks.
			delete(s.written, session.SessionID)
			return err
		}
		written = len(session.Messages)
	}
	s.written[session.SessionID] = written
	return nil
}

func (s *SessionStore) appendMessages(sessionID string, messages []model.Message) error {
	var lines []byte
	for _, message := range messages {
		line, err := json.Marshal(referringTo(message, s.hasImage))
		if err != nil {
			return fmt.Errorf("encode message: %w", err)
		}
		lines = append(append(lines, line...), '\n')
	}
	if err := s.unpackJournal(sessionID); err != nil {
		return err
	}
	journal, err := os.OpenFile(s.journalPath(sessionID), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("open the message journal: %w", err)
	}
	defer journal.Close()
	if _, err := journal.Write(lines); err != nil {
		return fmt.Errorf("append messages: %w", err)
	}
	if err := journal.Sync(); err != nil {
		return fmt.Errorf("sync the message journal: %w", err)
	}
	return nil
}

// readMessages drops a torn tail from the journal: the next save writes it again.
func (s *SessionStore) readMessages(sessionID string) ([]model.Message, error) {
	path := s.journalPath(sessionID)
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		if data, err = s.readPacked(sessionID); err != nil {
			return nil, err
		}
		messages, _ := parseJournal(data)
		return messages, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the message journal: %w", err)
	}
	messages, whole := parseJournal(data)
	if whole < len(data) {
		if err := os.Truncate(path, int64(whole)); err != nil {
			return nil, fmt.Errorf("drop the torn tail of the message journal: %w", err)
		}
	}
	return messages, nil
}

// parseJournal also says how many bytes the messages take. A line the node did
// not finish writing, up to its line break, is not a message.
func parseJournal(data []byte) (messages []model.Message, whole int) {
	messages = []model.Message{}
	for whole < len(data) {
		length := bytes.IndexByte(data[whole:], '\n')
		if length < 0 {
			break
		}
		if length > 0 {
			var message model.Message
			if err := json.Unmarshal(data[whole:whole+length], &message); err != nil {
				break
			}
			messages = append(messages, message)
		}
		whole += length + 1
	}
	return messages, whole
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
	messages, err := s.readMessages(sessionID)
	if err != nil {
		return nil, err
	}
	for _, message := range messages {
		s.restoreImages(message)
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
	for _, path := range []string{s.contextLogPath(sessionID), s.journalPath(sessionID), s.packedPath(sessionID), s.legacyPath(sessionID), s.statePath(sessionID)} {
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
