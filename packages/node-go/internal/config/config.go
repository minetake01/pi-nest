package config

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// ApprovalMode is the node's shell and MCP tool approval policy.
type ApprovalMode string

const (
	ApprovalSupervised ApprovalMode = "supervised"
	ApprovalAutoSafe   ApprovalMode = "auto_safe"
	ApprovalAllowAll   ApprovalMode = "allow_all"
)

type Config struct {
	HubURL            string
	HubToken          string
	NodeID            string
	HostOS            string
	StateDir          string
	ApprovalMode      ApprovalMode
	ModelSettingsPath string
	ModelsDevURL      string
}

func Load() (Config, error) {
	return LoadFrom(os.Getenv)
}

// LoadFrom reads the same environment contract the previous node used so a
// supervisor can launch the Go node without a second configuration format.
func LoadFrom(getenv func(string) string) (Config, error) {
	hubURL := strings.TrimSpace(getenv("PI_NEST_HUB_URL"))
	if hubURL == "" {
		hubURL = "http://127.0.0.1:8080"
	}
	if _, err := DeriveWebSocketURL(hubURL); err != nil {
		return Config{}, err
	}

	token := strings.TrimSpace(getenv("PI_NEST_HUB_TOKEN"))
	if token == "" {
		return Config{}, fmt.Errorf("PI_NEST_HUB_TOKEN is required")
	}

	nodeID := strings.TrimSpace(getenv("PI_NEST_NODE_ID"))
	if nodeID == "" {
		return Config{}, fmt.Errorf("PI_NEST_NODE_ID is required")
	}

	stateDir := strings.TrimSpace(getenv("PI_NEST_NODE_STATE_DIR"))
	if stateDir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return Config{}, fmt.Errorf("resolve home directory: %w", err)
		}
		stateDir = filepath.Join(home, ".pi-nest", "node")
	}

	rawApproval := strings.TrimSpace(getenv("PI_NEST_NODE_APPROVAL_MODE"))
	if rawApproval == "" {
		rawApproval = string(ApprovalAutoSafe)
	}
	approvalMode := ApprovalMode(rawApproval)
	switch approvalMode {
	case ApprovalSupervised, ApprovalAutoSafe, ApprovalAllowAll:
	default:
		return Config{}, fmt.Errorf("PI_NEST_NODE_APPROVAL_MODE must be supervised, auto_safe, or allow_all, got %q", rawApproval)
	}

	modelSettingsPath := strings.TrimSpace(getenv("PI_NEST_MODEL_SETTINGS"))
	if modelSettingsPath == "" {
		modelSettingsPath = filepath.Join(stateDir, "models.json")
	}
	modelsDevURL := strings.TrimSpace(getenv("PI_NEST_MODELS_DEV_URL"))
	if modelsDevURL == "" {
		modelsDevURL = "https://models.dev/api.json"
	}

	return Config{
		HubURL:            strings.TrimRight(hubURL, "/"),
		HubToken:          token,
		NodeID:            nodeID,
		HostOS:            DetectHostOS(runtime.GOOS),
		StateDir:          stateDir,
		ApprovalMode:      approvalMode,
		ModelSettingsPath: modelSettingsPath,
		ModelsDevURL:      modelsDevURL,
	}, nil
}

func DetectHostOS(goos string) string {
	switch goos {
	case "windows":
		return "windows"
	case "darwin":
		return "macos"
	default:
		return "linux"
	}
}

func (c Config) WebSocketURL() (string, error) {
	return DeriveWebSocketURL(c.HubURL)
}

func DeriveWebSocketURL(hubURL string) (string, error) {
	parsed, err := url.Parse(hubURL)
	if err != nil {
		return "", fmt.Errorf("PI_NEST_HUB_URL is not a URL: %w", err)
	}
	switch parsed.Scheme {
	case "http":
		parsed.Scheme = "ws"
	case "https":
		parsed.Scheme = "wss"
	default:
		return "", fmt.Errorf("PI_NEST_HUB_URL must use http or https, got %q", parsed.Scheme)
	}
	parsed.Path = strings.TrimRight(parsed.Path, "/") + "/ws"
	return parsed.String(), nil
}
