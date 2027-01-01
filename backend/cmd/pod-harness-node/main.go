package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/minetake01/pod-harness/backend/internal/authcli"
	"github.com/minetake01/pod-harness/backend/internal/config"
	"github.com/minetake01/pod-harness/backend/internal/runtime"
)

func main() {
	if len(os.Args) > 1 {
		if os.Args[1] == "auth" {
			os.Exit(authcli.Run(os.Args[2:], os.Getenv, os.Stdin, os.Stdout, os.Stderr))
		}
		run, ok := map[string]func([]string) error{"join": runJoin, "gui-link": runGUILink, "sidecar": runSidecar}[os.Args[1]]
		err := fmt.Errorf("使い方: pod-harness-node [join|auth|sidecar]")
		if ok {
			err = run(os.Args[2:])
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}

	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	logger := func(message string) {
		log.Print(message)
	}
	node := runtime.New(cfg, logger)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := node.Start(ctx); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("[node] %s is ready\n", node.NodeID())

	select {
	case <-ctx.Done():
		node.Stop()
	case err := <-node.Failed():
		node.Stop()
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
