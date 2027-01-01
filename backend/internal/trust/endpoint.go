package trust

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/minetake01/pod-harness/backend/internal/atomicfile"
)

// An endpoint is where a running node answers the GUI of the same PC. It proves
// nothing: whoever answers there has to hold the node's key.
type endpoint struct {
	URL string `json:"url"`
}

func EndpointPath(dir string) string { return filepath.Join(dir, "endpoint.json") }

func WriteEndpoint(dir, url string) error {
	return atomicfile.WriteJSON(EndpointPath(dir), endpoint{URL: url})
}

func ReadEndpoint(dir string) (string, error) {
	raw, err := os.ReadFile(EndpointPath(dir))
	if err != nil {
		return "", err
	}
	var file endpoint
	err = json.Unmarshal(raw, &file)
	return file.URL, err
}
