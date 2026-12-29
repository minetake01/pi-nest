package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/minetake01/pi-nest/backend/internal/config"
	"github.com/minetake01/pi-nest/backend/internal/sidecar"
)

// runSidecar installs and updates CLIProxyAPI on a node without a GUI.
func runSidecar(args []string) error {
	command := "status"
	if len(args) > 0 {
		command = args[0]
	}
	if len(args) > 1 || (command != "status" && command != "install" && command != "update") {
		return errors.New("使い方: pi-nest-node sidecar [status|install|update]")
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	installed, ctx := sidecar.Open(filepath.Join(cfg.StateDir, "sidecar")), context.Background()
	release, err := installed.Check(ctx)
	status := installed.Status()
	if command == "status" {
		if status.Version == "" {
			fmt.Println("CLIProxyAPI はインストールされていません")
		} else {
			fmt.Println("CLIProxyAPI", status.Version)
		}
		if status.UpdateAvailable {
			fmt.Printf("新しいバージョン %s があります\n", status.Latest)
		}
		return err
	}
	if err != nil {
		return err
	}
	if status.Version == release.Version {
		fmt.Printf("CLIProxyAPI %s は最新です\n", release.Version)
		return nil
	}
	if err := installed.Get(ctx, release, nil); err != nil {
		return err
	}
	// A node may be running the present version. It tries the new one at its next
	// start, and goes back when that does not work.
	if err := installed.Use(release.Version, func() error { return nil }); err != nil {
		return err
	}
	fmt.Printf("CLIProxyAPI %s をインストールしました。次にノードを起動したときから使います\n", release.Version)
	return nil
}
