// Package authcli stores API keys on a node without a GUI.
package authcli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/minetake01/pod-harness/backend/internal/config"
	"github.com/minetake01/pod-harness/backend/internal/model"
)

const usage = `使い方:
  pod-harness-node auth list                 API キーを保存してあるプロバイダーを表示する
  pod-harness-node auth set <プロバイダー>    標準入力から読んだ API キーを保存する
  pod-harness-node auth remove <プロバイダー> 保存した API キーを消す

保存先はノードのモデル設定（POD_HARNESS_MODEL_SETTINGS、またはノードの状態フォルダー）です。
`

// Run returns the exit code. A key travels on stdin, never in the arguments or the
// environment, where other programs could read it.
func Run(args []string, getenv func(string) string, stdin io.Reader, stdout, stderr io.Writer) int {
	run, ok := map[string]func(path, provider string, stdin io.Reader, stdout io.Writer) error{"set": set, "remove": remove, "list": list}[first(args)]
	if !ok || (len(args) == 2) != (args[0] != "list") {
		fmt.Fprint(stderr, usage)
		return 2
	}
	cfg, err := config.LoadFrom(getenv)
	if err == nil {
		err = run(cfg.ModelSettingsPath, strings.TrimPrefix(args[len(args)-1], "direct:"), stdin, stdout)
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}

func first(args []string) string {
	if len(args) == 0 {
		return ""
	}
	return args[0]
}

func list(path, _ string, _ io.Reader, stdout io.Writer) error {
	settings, err := model.LoadSettings(path)
	if err != nil {
		return err
	}
	stored := []string{}
	for id, credential := range settings.Providers {
		if credential.APIKey != "" {
			stored = append(stored, id)
		}
	}
	sort.Strings(stored)
	if len(stored) == 0 {
		stored = []string{"保存してある API キーはありません"}
	}
	_, err = fmt.Fprintln(stdout, strings.Join(stored, "\n"))
	return err
}

func set(path, provider string, stdin io.Reader, stdout io.Writer) error {
	key, err := bufio.NewReader(stdin).ReadString('\n')
	if err != nil && err != io.EOF {
		return err
	}
	if strings.TrimSpace(key) == "" {
		return errors.New("標準入力に API キーがありません")
	}
	if err := model.ChangeSettings(path, func(settings *model.Settings) error {
		return settings.SetProvider(provider, model.ProviderChange{APIKey: &key})
	}); err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "%s の API キーを保存しました\n", provider)
	return err
}

func remove(path, provider string, _ io.Reader, stdout io.Writer) error {
	if err := model.ChangeSettings(path, func(settings *model.Settings) error {
		if settings.Providers[provider].BaseURL != "" {
			// The endpoint may be one that needs no key.
			none := ""
			return settings.SetProvider(provider, model.ProviderChange{APIKey: &none})
		}
		return settings.RemoveProvider(provider)
	}); err != nil {
		return err
	}
	_, err := fmt.Fprintf(stdout, "%s の API キーを消しました\n", provider)
	return err
}
