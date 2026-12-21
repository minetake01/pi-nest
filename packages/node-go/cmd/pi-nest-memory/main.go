package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/minetake01/pi-nest/node-go/internal/memoryrunner"
)

func main() {
	cfg, err := loadConfig()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	logger := func(message string) { log.Print(message) }
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	runner, err := memoryrunner.New(ctx, cfg, logger)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	run := func() {
		result := runner.RunOnce(ctx)
		switch {
		case result.Err != nil:
			logger(fmt.Sprintf("[memory-runner] run failed: %v", result.Err))
		case result.Ran:
			logger(fmt.Sprintf("[memory-runner] %s processed %d events", result.RunID, result.EventCount))
		default:
			logger(fmt.Sprintf("[memory-runner] skipped: %s", result.SkippedReason))
		}
	}
	run()
	ticker := time.NewTicker(cfg.Interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			run()
		}
	}
}

func loadConfig() (memoryrunner.Config, error) {
	hubURL := strings.TrimSpace(os.Getenv("PI_NEST_HUB_URL"))
	if hubURL == "" {
		hubURL = "http://127.0.0.1:8080"
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return memoryrunner.Config{}, err
	}
	stateDir := strings.TrimSpace(os.Getenv("PI_NEST_MEMORY_STATE_DIR"))
	if stateDir == "" {
		stateDir = filepath.Join(home, ".pi-nest", "memory-runner", "state")
	}
	workDir := strings.TrimSpace(os.Getenv("PI_NEST_MEMORY_WORKDIR"))
	if workDir == "" {
		workDir = filepath.Join(home, ".pi-nest", "memory-runner", "workspace")
	}
	settingsPath := strings.TrimSpace(os.Getenv("PI_NEST_MODEL_SETTINGS"))
	if settingsPath == "" {
		settingsPath = filepath.Join(stateDir, "models.json")
	}
	cursorName := strings.TrimSpace(os.Getenv("PI_NEST_MEMORY_CURSOR"))
	if cursorName == "" {
		cursorName = "memory/global"
	}
	interval := 300 * time.Second
	if raw := strings.TrimSpace(os.Getenv("PI_NEST_MEMORY_INTERVAL_MS")); raw != "" {
		if value, err := strconv.Atoi(raw); err == nil && value >= 1000 {
			interval = time.Duration(value) * time.Millisecond
		}
	}
	onlyWhenIdle := os.Getenv("PI_NEST_MEMORY_ONLY_WHEN_IDLE") != "false"
	return memoryrunner.Config{
		HubURL:            strings.TrimRight(hubURL, "/"),
		MemoryToken:       strings.TrimSpace(os.Getenv("PI_NEST_MEMORY_TOKEN")),
		Model:             strings.TrimSpace(os.Getenv("PI_NEST_MEMORY_MODEL")),
		CursorName:        cursorName,
		Interval:          interval,
		OnlyWhenIdle:      onlyWhenIdle,
		WorkDir:           workDir,
		StateDir:          stateDir,
		ModelSettingsPath: settingsPath,
	}, nil
}
