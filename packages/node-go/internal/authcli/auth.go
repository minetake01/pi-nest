package authcli

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/minetake01/pi-nest/node-go/internal/model"
)

func usage(w io.Writer) {
	fmt.Fprint(w, strings.Join([]string{
		"Usage:",
		"  pi-nest-node auth list                 — providers with stored credentials",
		"  pi-nest-node auth set <provider>       — read an API key from stdin",
		"  pi-nest-node auth remove <provider>    — delete the stored credential",
		"",
		"Credentials live in the node model settings (PI_NEST_MODEL_SETTINGS or the node state directory).",
		"",
	}, "\n"))
}

// Run manages the API keys the Go node reads from its model settings. Keys
// travel on stdin, never argv or the environment, and the settings file is
// replaced atomically with owner-only permissions.
func Run(args []string, getenv func(string) string, stdin io.Reader, stdout, stderr io.Writer) int {
	sub := ""
	provider := ""
	if len(args) > 0 {
		sub = args[0]
	}
	if len(args) > 1 {
		provider = args[1]
	}
	settingsPath := resolveSettingsPath(getenv)
	switch sub {
	case "list":
		if len(args) > 1 {
			usage(stderr)
			return 2
		}
		settings, err := model.LoadSettings(settingsPath)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		names := make([]string, 0, len(settings.Providers))
		for name, credential := range settings.Providers {
			if credential.APIKey != "" {
				names = append(names, name)
			}
		}
		sort.Strings(names)
		if len(names) == 0 {
			fmt.Fprintln(stdout, "no stored credentials")
			return 0
		}
		for _, name := range names {
			fmt.Fprintf(stdout, "%s\tapi_key\tconfigured\tstored\n", name)
		}
		return 0
	case "set":
		if len(args) != 2 || provider == "" {
			usage(stderr)
			return 2
		}
		key, err := readKey(stdin)
		if err != nil || strings.TrimSpace(key) == "" {
			fmt.Fprintln(stderr, "auth: no key on stdin")
			return 1
		}
		settings, err := loadForWrite(settingsPath)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		name := providerName(provider)
		credential := settings.Providers[name]
		credential.APIKey = strings.TrimSpace(key)
		settings.Providers[name] = credential
		if err := saveSettings(settingsPath, settings); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		fmt.Fprintf(stdout, "stored credential for %s\n", name)
		return 0
	case "remove":
		if len(args) != 2 || provider == "" {
			usage(stderr)
			return 2
		}
		settings, err := loadForWrite(settingsPath)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		name := providerName(provider)
		credential, exists := settings.Providers[name]
		if exists {
			credential.APIKey = ""
			if credential.BaseURL == "" && len(credential.Headers) == 0 {
				delete(settings.Providers, name)
			} else {
				settings.Providers[name] = credential
			}
		}
		if err := saveSettings(settingsPath, settings); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		fmt.Fprintf(stdout, "removed credential for %s\n", name)
		return 0
	default:
		usage(stderr)
		if sub == "" {
			return 0
		}
		return 2
	}
}

func providerName(value string) string {
	return strings.TrimPrefix(strings.TrimSpace(value), "direct:")
}

func resolveSettingsPath(getenv func(string) string) string {
	if value := strings.TrimSpace(getenv("PI_NEST_MODEL_SETTINGS")); value != "" {
		return value
	}
	stateDir := strings.TrimSpace(getenv("PI_NEST_NODE_STATE_DIR"))
	if stateDir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			home = "."
		}
		stateDir = filepath.Join(home, ".pi-nest", "node")
	}
	return filepath.Join(stateDir, "models.json")
}

func loadForWrite(path string) (*model.Settings, error) {
	settings, err := model.LoadSettings(path)
	if err != nil {
		return nil, err
	}
	if settings.Providers == nil {
		settings.Providers = map[string]model.ProviderCredential{}
	}
	return settings, nil
}

func saveSettings(path string, settings *model.Settings) error {
	data, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(path), "models-*.tmp")
	if err != nil {
		return err
	}
	tempPath := temp.Name()
	defer os.Remove(tempPath)
	if err := temp.Chmod(0o600); err != nil {
		_ = temp.Close()
		return err
	}
	if _, err := temp.Write(data); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	return os.Rename(tempPath, path)
}

func readKey(stdin io.Reader) (string, error) {
	reader := bufio.NewReader(stdin)
	line, err := reader.ReadString('\n')
	if err != nil && err != io.EOF {
		return "", err
	}
	return line, nil
}
