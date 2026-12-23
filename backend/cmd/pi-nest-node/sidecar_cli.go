package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/minetake01/pi-nest/backend/internal/sidecar"
)

// runSidecarCLI is the opt-in entry point for installing and updating
// CLIProxyAPI. The node never downloads the sidecar on its own.
func runSidecarCLI(args []string) error {
	stateDir := os.Getenv("PI_NEST_NODE_STATE_DIR")
	if stateDir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		stateDir = filepath.Join(home, ".pi-nest", "node")
	}
	manager := sidecar.NewManager(filepath.Join(stateDir, "sidecar"))
	ctx := context.Background()

	command := "status"
	if len(args) > 0 {
		command = args[0]
	}
	switch command {
	case "status":
		state, err := manager.CurrentState()
		if err != nil {
			return err
		}
		if state.Version == "" {
			fmt.Println("sidecar: not installed")
			return nil
		}
		fmt.Printf("sidecar: version %s installed=%v\n", state.Version, manager.Installed(state.Version))
		release, available, err := manager.CheckForUpdate(ctx, state.Version)
		if err != nil {
			fmt.Printf("update check failed: %v\n", err)
			return nil
		}
		if available {
			fmt.Printf("update available: %s\n", release.Version)
		} else {
			fmt.Println("sidecar: up to date")
		}
		return nil
	case "install", "update":
		release, err := manager.Latest(ctx)
		if err != nil {
			return err
		}
		if command == "update" {
			state, err := manager.CurrentState()
			if err != nil {
				return err
			}
			if state.Version == release.Version {
				fmt.Println("sidecar: up to date")
				return nil
			}
		}
		if err := manager.Install(ctx, release); err != nil {
			return err
		}
		if err := manager.SaveVersion(release.Version); err != nil {
			return err
		}
		fmt.Printf("sidecar %s installed; it starts with the next node launch\n", release.Version)
		return nil
	default:
		return fmt.Errorf("usage: pi-nest-node sidecar [status|install|update]")
	}
}
