package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"

	"github.com/minetake01/pod-harness/backend/internal/config"
	"github.com/minetake01/pod-harness/backend/internal/guilink"
	"github.com/minetake01/pod-harness/backend/internal/hubclient"
	"github.com/minetake01/pod-harness/backend/internal/trust"
)

// runJoin registers a PC without a GUI, or tells a registered one where its Hub
// is now.
func runJoin(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("使い方: pod-harness-node join <Hub の場所。例: 192.168.1.10:8080>")
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	address, err := hubclient.NormalizeURL(args[0])
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	store, err := trust.OpenStore(cfg.StateDir)
	if err != nil {
		return err
	}
	if registry := store.Registry(); registry != nil {
		key, err := trust.OpenKey(cfg.StateDir)
		if err != nil {
			return err
		}
		if known, err := hubclient.Dial(key, address, registry.Hub()); err == nil {
			if log, err := hubclient.Registered(ctx, known); err == nil && log != nil {
				if _, err := store.Follow(log); err != nil {
					return err
				}
				if _, ok := store.Registry().Active(key.ID()); ok {
					fmt.Println("このノードは登録済みです。Hub の場所を保存しました")
					return store.Pin(address, store.Registry())
				}
			}
		}
	}
	key, err := trust.NewKey()
	if err != nil {
		return err
	}
	client, _, err := hubclient.Probe(ctx, key, address)
	if err != nil {
		return err
	}
	fmt.Printf("%s として登録します。登録済みの GUI で、設定 → 機器 を開いて確認を始めてください\n", cfg.NodeID)
	device := trust.Device{Key: key.ID(), Role: trust.RoleNode, Name: cfg.NodeID, SealKey: key.SealID()}
	registry, err := hubclient.Pair(ctx, client, device, func(number string) {
		fmt.Printf("\n    確認番号: %s\n\nGUI に同じ番号が出ていれば、GUI で「登録する」を押してください\n", number)
	})
	if err != nil {
		return err
	}
	if err := key.Save(cfg.StateDir); err != nil {
		return err
	}
	if err := store.Pin(address, registry); err != nil {
		return err
	}
	fmt.Println("登録しました。pod-harness-node を起動してください")
	return nil
}

// runGUILink serves the desktop shell, which passes its own folder.
func runGUILink(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: pod-harness-node gui-link <folder>")
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	name, err := os.Hostname()
	if err != nil {
		return err
	}
	return guilink.Serve(guilink.Options{Dir: args[0], NodeDir: cfg.StateDir, Name: name, NodeName: cfg.NodeID}, os.Stdin, os.Stdout)
}
