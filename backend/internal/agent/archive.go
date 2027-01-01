package agent

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/minetake01/pod-harness/backend/internal/atomicfile"
	"github.com/minetake01/pod-harness/backend/internal/packed"
)

// The journal of a session that rests is kept compressed. It can be read as it
// is, and becomes a journal again when a message is added. While both files are
// there, because the node stopped in between, the journal is the one that counts.

const journalSuffix = ".messages.jsonl"

func (s *SessionStore) packedPath(sessionID string) string {
	return s.journalPath(sessionID) + packed.Ending
}

// Resting lists the sessions with a journal that did not grow since the given time.
func (s *SessionStore) Resting(since time.Time) ([]string, error) {
	entries, err := os.ReadDir(s.root)
	if err != nil {
		return nil, fmt.Errorf("list sessions: %w", err)
	}
	ids := []string{}
	for _, entry := range entries {
		id, isJournal := strings.CutSuffix(entry.Name(), journalSuffix)
		if !isJournal {
			continue
		}
		info, err := entry.Info()
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("list sessions: %w", err)
		}
		if info.ModTime().Before(since) {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

// Pack compresses the journal of a session, unless it changes meanwhile.
func (s *SessionStore) Pack(sessionID string) error {
	if err := validateSessionID(sessionID); err != nil {
		return err
	}
	path := s.journalPath(sessionID)
	before, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("pack the message journal: %w", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("pack the message journal: %w", err)
	}
	// This takes the longest, so it does not hold up the other sessions.
	small, err := packed.Pack(data)
	if err != nil {
		return fmt.Errorf("pack the message journal: %w", err)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	now, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("pack the message journal: %w", err)
	}
	if now.Size() != int64(len(data)) || !now.ModTime().Equal(before.ModTime()) {
		return nil
	}
	if err := atomicfile.Write(s.packedPath(sessionID), small, atomicfile.Private); err != nil {
		return fmt.Errorf("write the packed journal: %w", err)
	}
	stored, err := s.readPacked(sessionID)
	if err != nil {
		return err
	}
	if !bytes.Equal(stored, data) {
		return fmt.Errorf("the packed journal of %s differs from the journal", sessionID)
	}
	if err := os.Remove(path); err != nil {
		return fmt.Errorf("remove the packed session's journal: %w", err)
	}
	return nil
}

// readPacked returns nothing for a session that has no packed journal.
func (s *SessionStore) readPacked(sessionID string) ([]byte, error) {
	data, err := os.ReadFile(s.packedPath(sessionID))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err == nil {
		data, err = packed.Unpack(data)
	}
	if err != nil {
		return nil, fmt.Errorf("read the packed journal %s: %w", filepath.Base(s.packedPath(sessionID)), err)
	}
	return data, nil
}

// unpackJournal makes sure that messages can be appended.
func (s *SessionStore) unpackJournal(sessionID string) error {
	_, err := os.Stat(s.journalPath(sessionID))
	if err == nil {
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("open the message journal: %w", err)
	}
	data, err := s.readPacked(sessionID)
	if err != nil || data == nil {
		return err
	}
	_, whole := parseJournal(data)
	if err := atomicfile.Write(s.journalPath(sessionID), data[:whole], atomicfile.Private); err != nil {
		return fmt.Errorf("unpack the message journal: %w", err)
	}
	// If it stays, the journal still counts, and the next Pack replaces it.
	_ = os.Remove(s.packedPath(sessionID))
	return nil
}
