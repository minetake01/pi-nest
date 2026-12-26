package voice

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"

	"github.com/minetake01/pi-nest/backend/internal/model"
)

const (
	// idle is how long the model stays in memory without being used.
	idle = 5 * time.Minute
	// startTime leaves room for a first start, when a GPU driver compiles.
	startTime = 90 * time.Second
	// contextTokens hold four minutes of speech, its context and its text.
	contextTokens = 8192
)

// server is a running llama-server with one model.
type server struct {
	model  string
	client *model.OpenAICompatible
	cmd    *exec.Cmd
	exited chan struct{}
	used   time.Time
}

func (s *server) stop() {
	_ = s.cmd.Process.Kill()
	select {
	case <-s.exited:
	case <-time.After(5 * time.Second):
	}
}

// running is nil also for a server that ended by itself.
func (l *Local) running() *server {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.server == nil {
		return nil
	}
	select {
	case <-l.server.exited:
		l.server = nil
	default:
	}
	return l.server
}

func (l *Local) stopServer() {
	if running := l.running(); running != nil {
		running.stop()
	}
}

func (l *Local) start(ctx context.Context, build string, item localModel) (*server, error) {
	port, err := freePort()
	if err != nil {
		return nil, err
	}
	key := rand.Text()
	address := "http://127.0.0.1:" + strconv.Itoa(port)
	client, err := model.NewOpenAICompatible(model.OpenAICompatibleConfig{BaseURL: address + "/v1", APIKey: key})
	if err != nil {
		return nil, err
	}
	logPath := filepath.Join(l.dir, "server.log")
	log, err := os.Create(logPath)
	if err != nil {
		return nil, err
	}
	// The child has its own copy of the handle.
	defer log.Close()
	command := exec.Command(l.binary(build),
		"--model", l.modelPath(item.files[0]), "--mmproj", l.modelPath(item.files[1]),
		"--host", "127.0.0.1", "--port", strconv.Itoa(port), "--no-ui", "--offline",
		"--ctx-size", strconv.Itoa(contextTokens), "--parallel", "1",
		"--sleep-idle-seconds", strconv.Itoa(int(idle.Seconds())))
	// Not an argument: every program of this user could read it there.
	command.Env = append(os.Environ(), "LLAMA_API_KEY="+key)
	command.Stdout, command.Stderr = log, log
	if err := command.Start(); err != nil {
		return nil, fmt.Errorf("start llama.cpp: %w", err)
	}
	started := &server{model: item.id, client: client, cmd: command, exited: make(chan struct{})}
	go func() {
		_ = command.Wait()
		close(started.exited)
	}()
	l.mu.Lock()
	l.server = started
	closed := l.life.Err() != nil
	l.mu.Unlock()
	if closed {
		started.stop()
		return nil, l.life.Err()
	}
	if err := started.ready(ctx, address); err != nil {
		started.stop()
		return nil, fmt.Errorf("%w（記録: %s）", err, logPath)
	}
	return started, nil
}

func (s *server) ready(ctx context.Context, address string) error {
	ctx, cancel := context.WithTimeout(ctx, startTime)
	defer cancel()
	for {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, address+"/health", nil)
		if err != nil {
			return err
		}
		if response, err := http.DefaultClient.Do(request); err == nil {
			_ = response.Body.Close()
			if response.StatusCode == http.StatusOK {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("llama.cpp did not become ready: %w", ctx.Err())
		case <-s.exited:
			return fmt.Errorf("llama.cpp exited while starting")
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func freePort() (int, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer listener.Close()
	return listener.Addr().(*net.TCPAddr).Port, nil
}

// silence is one second of it as a WAV file.
func silence() []byte {
	const rate = 16000
	var wav bytes.Buffer
	wav.WriteString("RIFF")
	_ = binary.Write(&wav, binary.LittleEndian, uint32(36+2*rate))
	wav.WriteString("WAVEfmt ")
	_ = binary.Write(&wav, binary.LittleEndian, struct {
		Size                uint32
		Format, Channels    uint16
		Rate, BytesPerSec   uint32
		BytesPerFrame, Bits uint16
	}{16, 1, 1, rate, 2 * rate, 2, 16})
	wav.WriteString("data")
	_ = binary.Write(&wav, binary.LittleEndian, uint32(2*rate))
	wav.Write(make([]byte, 2*rate))
	return wav.Bytes()
}
