// Package epoch numbers a node's connections to the Hub, so that the Hub can
// tell a new one from an older one that has not ended yet. Who the node is, its
// device key says.
package epoch

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/minetake01/pod-harness/backend/internal/atomicfile"
)

const first uint64 = 1

type file struct {
	Version int    `json:"version"`
	Epoch   uint64 `json:"epoch"`
}

// Counter owns the number of the last connection, which outlives the node.
type Counter struct {
	mu   sync.Mutex
	path string
	last uint64
}

func Open(stateDir string) (*Counter, error) {
	// The name is older than the device keys. Under another one the numbers would
	// start over, and a Hub that remembers a higher one would refuse the node.
	counter := &Counter{path: filepath.Join(stateDir, "node-identity.json"), last: first}
	raw, err := os.ReadFile(counter.path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read connection epoch: %w", err)
	}
	var saved file
	if err == nil && json.Unmarshal(raw, &saved) == nil && saved.Version == 1 && saved.Epoch >= first {
		counter.last = saved.Epoch
	}
	return counter, counter.save(counter.last)
}

// Next is the number of a new connection.
func (c *Counter) Next() (uint64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.save(c.last + 1); err != nil {
		return 0, err
	}
	c.last++
	return c.last, nil
}

func (c *Counter) save(epoch uint64) error {
	if err := atomicfile.WriteJSON(c.path, file{Version: 1, Epoch: epoch}); err != nil {
		return fmt.Errorf("write connection epoch: %w", err)
	}
	return nil
}
