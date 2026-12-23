package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/minetake01/pi-nest/backend/internal/blob"
	"github.com/minetake01/pi-nest/backend/internal/hub"
	"github.com/minetake01/pi-nest/backend/internal/hubdb"
	"github.com/minetake01/pi-nest/backend/internal/memory"
	"github.com/minetake01/pi-nest/backend/internal/memoryrunner"
	"github.com/minetake01/pi-nest/backend/internal/model"
	"github.com/minetake01/pi-nest/backend/internal/modelhost"
)

type config struct {
	address           string
	dataDir           string
	databasePath      string
	modelSettings     string
	modelsDevURL      string
	tokens            []hub.Token
	nodeTimeout       time.Duration
	heartbeatInterval time.Duration
	heartbeatTimeout  time.Duration
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "--version" {
		fmt.Println(hub.Version)
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	logger := func(message string) { log.Print(message) }
	blobs, err := openBlobs(ctx, cfg.dataDir)
	if err != nil {
		return err
	}
	db, err := hubdb.Open(ctx, cfg.databasePath)
	if err != nil {
		return err
	}
	defer db.Close()
	// Bound before the slower parts, so that a second Hub on the port fails
	// before it starts a sidecar.
	listener, err := net.Listen("tcp", cfg.address)
	if err != nil {
		return err
	}
	defer listener.Close()

	models, err := modelhost.Open(ctx, modelhost.Config{
		Dir: cfg.dataDir, SettingsPath: cfg.modelSettings, CatalogURL: cfg.modelsDevURL, Logger: logger,
	})
	if err != nil {
		return err
	}
	defer models.Close()
	turns := hub.NewTurns()
	runner, err := memoryrunner.New(memoryrunner.Config{
		Dir: filepath.Join(cfg.dataDir, "memory-runner"), DB: db, Models: models, Idle: turns.Idle, Logger: logger,
	})
	if err != nil {
		return err
	}
	service, err := hub.New(hub.Options{
		DB: db, Blobs: blobs, Tokens: cfg.tokens, Models: models, Runner: runner, Memory: memory.NewStore(blobs, db),
		NodeRequestTimeout: cfg.nodeTimeout, HeartbeatInterval: cfg.heartbeatInterval, HeartbeatTimeout: cfg.heartbeatTimeout,
		Logger: logger,
	}, turns)
	if err != nil {
		return err
	}

	running := make(chan struct{})
	runnerCtx, stopRunner := context.WithCancel(ctx)
	go func() {
		defer close(running)
		runner.Run(runnerCtx, service.Tools())
	}()
	server := &http.Server{Handler: service.Handler(), ReadHeaderTimeout: 30 * time.Second}
	failed := make(chan error, 1)
	go func() { failed <- server.Serve(listener) }()
	logger(fmt.Sprintf("PiNest Hub %s listening on http://%s", hub.Version, listener.Addr()))

	select {
	case <-ctx.Done():
	case err = <-failed:
	}
	logger("PiNest Hub shutting down")
	stopRunner()
	service.Close()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if shutdownErr := server.Shutdown(shutdownCtx); shutdownErr != nil {
		_ = server.Close()
	}
	<-running
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func env(name, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(name)); value != "" {
		return value
	}
	return fallback
}

func loadConfig() (config, error) {
	dataDir := env("PI_NEST_HUB_DATA_DIR", "./data")
	cfg := config{
		address:       net.JoinHostPort(env("PI_NEST_HUB_HOST", "127.0.0.1"), env("PI_NEST_HUB_PORT", "8080")),
		dataDir:       dataDir,
		databasePath:  env("PI_NEST_HUB_DB_PATH", filepath.Join(dataDir, "hub.sqlite")),
		modelSettings: env("PI_NEST_HUB_MODEL_SETTINGS", filepath.Join(dataDir, "models.json")),
		modelsDevURL:  env("PI_NEST_MODELS_DEV_URL", model.ModelsDevURL),
	}
	raw := env("PI_NEST_HUB_BEARER_TOKENS", "")
	if raw == "" {
		return cfg, fmt.Errorf("PI_NEST_HUB_BEARER_TOKENS is required")
	}
	if err := json.Unmarshal([]byte(raw), &cfg.tokens); err != nil {
		return cfg, fmt.Errorf("PI_NEST_HUB_BEARER_TOKENS must be a JSON array of tokens: %w", err)
	}
	for _, duration := range []struct {
		name     string
		fallback int
		target   *time.Duration
	}{
		{"PI_NEST_HUB_NODE_TIMEOUT_MS", 30_000, &cfg.nodeTimeout},
		{"PI_NEST_HUB_HEARTBEAT_INTERVAL_MS", 15_000, &cfg.heartbeatInterval},
		{"PI_NEST_HUB_HEARTBEAT_TIMEOUT_MS", 45_000, &cfg.heartbeatTimeout},
	} {
		value, err := strconv.Atoi(env(duration.name, strconv.Itoa(duration.fallback)))
		if err != nil || value < 1 {
			return cfg, fmt.Errorf("%s must be a positive integer", duration.name)
		}
		*duration.target = time.Duration(value) * time.Millisecond
	}
	return cfg, nil
}

func openBlobs(ctx context.Context, dataDir string) (blob.Store, error) {
	switch driver := env("PI_NEST_HUB_BLOB_DRIVER", "local"); driver {
	case "local":
		return blob.NewLocal(env("PI_NEST_HUB_BLOB_DIR", filepath.Join(dataDir, "blobs")))
	case "s3":
		cfg := blob.S3Config{
			Bucket: env("PI_NEST_HUB_S3_BUCKET", ""), Region: env("PI_NEST_HUB_S3_REGION", ""),
			Endpoint: env("PI_NEST_HUB_S3_ENDPOINT", ""), Prefix: env("PI_NEST_HUB_S3_PREFIX", ""),
		}
		if cfg.Bucket == "" || cfg.Region == "" {
			return nil, fmt.Errorf("PI_NEST_HUB_S3_BUCKET and PI_NEST_HUB_S3_REGION are required")
		}
		var err error
		if cfg.ForcePathStyle, err = strconv.ParseBool(env("PI_NEST_HUB_S3_FORCE_PATH_STYLE", "false")); err != nil {
			return nil, fmt.Errorf("PI_NEST_HUB_S3_FORCE_PATH_STYLE must be true or false")
		}
		return blob.NewS3(ctx, cfg)
	default:
		return nil, fmt.Errorf("PI_NEST_HUB_BLOB_DRIVER must be local or s3: %s", driver)
	}
}
