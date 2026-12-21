package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/minetake01/pi-nest/node-go/internal/config"
	"github.com/minetake01/pi-nest/node-go/internal/runtime"
)

func main() {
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
	fmt.Printf("[node] %s connected to %s (approval=%s)\n", cfg.NodeID, cfg.HubURL, cfg.ApprovalMode)

	<-ctx.Done()
	node.Stop()
}
