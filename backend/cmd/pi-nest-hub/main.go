package main

import (
	"context"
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
	"github.com/minetake01/pi-nest/backend/internal/trust"
)

type config struct {
	address           string
	dataDir           string
	databasePath      string
	modelSettings     string
	modelsDevURL      string
	setupCode         string
	tools             toolsConfig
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
	toolsListener, err := cfg.tools.listen()
	if err != nil {
		return err
	}
	defer toolsListener.Close()

	key, err := trust.OpenKey(cfg.dataDir)
	if err != nil {
		return err
	}
	devices, err := trust.OpenStore(cfg.dataDir)
	if err != nil {
		return err
	}
	if registry := devices.Registry(); registry != nil && registry.Hub() != key.ID() {
		return fmt.Errorf("the device log in %s belongs to another Hub key", cfg.dataDir)
	}
	tlsConfig, err := key.ServerTLS()
	if err != nil {
		return err
	}

	models, err := modelhost.Open(ctx, modelhost.Config{
		Dir: cfg.dataDir, SettingsPath: cfg.modelSettings, CatalogURL: cfg.modelsDevURL, Logger: logger,
	})
	if err != nil {
		return err
	}
	defer models.Close()
	turns := hub.NewTurns()
	memories := memory.NewStore(blobs, db)
	runner, err := memoryrunner.New(memoryrunner.Config{
		Dir: filepath.Join(cfg.dataDir, "memory-runner"), DB: db, Memory: memories, Models: models, Idle: turns.Idle, Logger: logger,
	})
	if err != nil {
		return err
	}
	service, err := hub.New(hub.Options{
		DB: db, Blobs: blobs, Dir: cfg.dataDir, Key: key, Devices: devices, SetupCode: cfg.setupCode, Models: models, Runner: runner, Memory: memories,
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
		runner.Run(runnerCtx)
	}()
	// A WebSocket needs HTTP/1.
	var http1 http.Protocols
	http1.SetHTTP1(true)
	server := &http.Server{Handler: service.Handler(), ReadHeaderTimeout: 30 * time.Second, TLSConfig: tlsConfig, Protocols: &http1}
	tools := &http.Server{Handler: service.ToolsHandler(), ReadHeaderTimeout: 30 * time.Second}
	failed := make(chan error, 2)
	go func() { failed <- server.ServeTLS(listener, "", "") }()
	go func() { failed <- cfg.tools.serve(tools, toolsListener) }()
	logger(fmt.Sprintf("PiNest Hub %s listening on %s, for external tools on %s", hub.Version, listener.Addr(), toolsListener.Addr()))
	if devices.Registry() == nil {
		logger("この Hub はまだセットアップされていません。GUI で接続し、次の登録コードを入力してください: " + cfg.setupCode)
	}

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
	_ = tools.Close()
	<-running
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// toolsConfig is where external programs connect. Their token travels with each
// request, so beyond this machine it needs a certificate.
type toolsConfig struct{ host, port, cert, key string }

func loadTools() (toolsConfig, error) {
	cfg := toolsConfig{
		host: env("PI_NEST_HUB_TOOLS_HOST", "127.0.0.1"), port: env("PI_NEST_HUB_TOOLS_PORT", "8081"),
		cert: env("PI_NEST_HUB_TOOLS_TLS_CERT", ""), key: env("PI_NEST_HUB_TOOLS_TLS_KEY", ""),
	}
	address := net.ParseIP(cfg.host)
	local := cfg.host == "localhost" || (address != nil && address.IsLoopback())
	if (cfg.cert == "") != (cfg.key == "") {
		return cfg, fmt.Errorf("PI_NEST_HUB_TOOLS_TLS_CERT and PI_NEST_HUB_TOOLS_TLS_KEY belong together")
	}
	if !local && cfg.cert == "" {
		return cfg, fmt.Errorf("PI_NEST_HUB_TOOLS_HOST beyond this machine needs PI_NEST_HUB_TOOLS_TLS_CERT and PI_NEST_HUB_TOOLS_TLS_KEY")
	}
	return cfg, nil
}

func (c toolsConfig) listen() (net.Listener, error) {
	return net.Listen("tcp", net.JoinHostPort(c.host, c.port))
}

func (c toolsConfig) serve(server *http.Server, listener net.Listener) error {
	if c.cert == "" {
		return server.Serve(listener)
	}
	return server.ServeTLS(listener, c.cert, c.key)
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
	cfg.setupCode = env("PI_NEST_HUB_SETUP_CODE", trust.NewCode())
	if _, err := trust.SetupProof(cfg.setupCode, "", "", ""); err != nil {
		return cfg, fmt.Errorf("PI_NEST_HUB_SETUP_CODE: %w", err)
	}
	var err error
	if cfg.tools, err = loadTools(); err != nil {
		return cfg, err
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
