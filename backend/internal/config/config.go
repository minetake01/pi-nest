package config

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// ApprovalMode is the node's shell and MCP tool approval policy.
type ApprovalMode string

const (
	ApprovalSupervised ApprovalMode = "supervised"
	ApprovalAutoSafe   ApprovalMode = "auto_safe"
	ApprovalAllowAll   ApprovalMode = "allow_all"
)

// DefaultNodePort is one that other programs seldom take.
const DefaultNodePort = 47082

// ParseApprovalMode accepts exactly the modes the gate implements.
func ParseApprovalMode(value string) (ApprovalMode, error) {
	switch mode := ApprovalMode(value); mode {
	case ApprovalSupervised, ApprovalAutoSafe, ApprovalAllowAll:
		return mode, nil
	default:
		return "", fmt.Errorf("approval mode must be supervised, auto_safe, or allow_all, got %q", value)
	}
}

// ApprovalMode and the SessionMonitor fields are what a node uses until the
// GUI saves its own values in the node settings.
type Config struct {
	// NodeID is the name the node asks for when it is registered. The
	// registration then decides it, and HubURL.
	NodeID   string
	HubURL   string
	HostOS   string
	StateDir string
	// ListenHost and ListenPort are where the node answers GUIs. An empty host
	// means all networks of this PC.
	ListenHost        string
	ListenPort        int
	ApprovalMode      ApprovalMode
	ModelSettingsPath string
	ModelsDevURL      string

	// SessionMonitorType is empty when the monitor is disabled. When set it
	// selects the monitor's model interface ("llm").
	SessionMonitorType     string
	SessionMonitorModel    string
	SessionMonitorInterval time.Duration
}

func Load() (Config, error) {
	return LoadFrom(os.Getenv)
}

func LoadFrom(getenv func(string) string) (Config, error) {
	nodeID := strings.TrimSpace(getenv("PI_NEST_NODE_ID"))
	if nodeID == "" {
		hostname, err := os.Hostname()
		if err != nil {
			return Config{}, fmt.Errorf("PI_NEST_NODE_ID is not set and the computer name is unknown: %w", err)
		}
		nodeID = hostname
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
	approvalMode, err := ParseApprovalMode(rawApproval)
	if err != nil {
		return Config{}, fmt.Errorf("PI_NEST_NODE_APPROVAL_MODE: %w", err)
	}

	modelSettingsPath := strings.TrimSpace(getenv("PI_NEST_MODEL_SETTINGS"))
	if modelSettingsPath == "" {
		modelSettingsPath = filepath.Join(stateDir, "models.json")
	}
	modelsDevURL := strings.TrimSpace(getenv("PI_NEST_MODELS_DEV_URL"))
	if modelsDevURL == "" {
		modelsDevURL = "https://models.dev/api.json"
	}
	monitorType := strings.TrimSpace(getenv("PI_NEST_SESSION_MONITOR_TYPE"))
	monitorModel := strings.TrimSpace(getenv("PI_NEST_SESSION_MONITOR_MODEL"))
	if monitorType != "" {
		if monitorType != "llm" && monitorType != "decision" {
			return Config{}, fmt.Errorf("PI_NEST_SESSION_MONITOR_TYPE must be llm or decision, got %q", monitorType)
		}
		if monitorModel == "" {
			return Config{}, fmt.Errorf("PI_NEST_SESSION_MONITOR_MODEL is required when PI_NEST_SESSION_MONITOR_TYPE is set")
		}
	}
	listenPort := DefaultNodePort
	if raw := strings.TrimSpace(getenv("PI_NEST_NODE_PORT")); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 0 || value > 65535 {
			return Config{}, fmt.Errorf("PI_NEST_NODE_PORT must be a port number, or 0 for any free one")
		}
		listenPort = value
	}
	monitorInterval := 30 * time.Second
	if raw := strings.TrimSpace(getenv("PI_NEST_SESSION_MONITOR_INTERVAL_MS")); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 1000 {
			return Config{}, fmt.Errorf("PI_NEST_SESSION_MONITOR_INTERVAL_MS must be an integer >= 1000")
		}
		monitorInterval = time.Duration(value) * time.Millisecond
	}

	return Config{
		NodeID:             nodeID,
		HostOS:             DetectHostOS(runtime.GOOS),
		StateDir:           stateDir,
		ListenHost:         strings.TrimSpace(getenv("PI_NEST_NODE_HOST")),
		ListenPort:         listenPort,
		ApprovalMode:       approvalMode,
		ModelSettingsPath:  modelSettingsPath,
		ModelsDevURL:       modelsDevURL,
		SessionMonitorType: monitorType, SessionMonitorModel: monitorModel, SessionMonitorInterval: monitorInterval,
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
