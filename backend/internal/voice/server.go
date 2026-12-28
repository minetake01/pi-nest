package voice

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"path/filepath"
	"strconv"
	"time"

	"github.com/minetake01/pi-nest/backend/internal/model"
	"github.com/minetake01/pi-nest/backend/internal/program"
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
	*program.Running
	model  string
	client *model.OpenAICompatible
	used   time.Time
}

// running is nil also for a server that ended by itself.
func (l *Local) running() *server {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.server == nil {
		return nil
	}
	select {
	case <-l.server.Exited():
		l.server = nil
	default:
	}
	return l.server
}

func (l *Local) stopServer() {
	if running := l.running(); running != nil {
		running.Stop()
	}
}

func (l *Local) start(ctx context.Context, version string, item localModel) (*server, error) {
	// The end of this node ends also a server that is still starting.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(l.life, cancel)()
	key := rand.Text()
	running, err := l.program.Start(ctx, version, program.Launch{
		Args: func(port int) ([]string, error) {
			return []string{
				"--model", l.modelPath(item.files[0]), "--mmproj", l.modelPath(item.files[1]),
				"--host", "127.0.0.1", "--port", strconv.Itoa(port), "--no-ui", "--offline",
				"--ctx-size", strconv.Itoa(contextTokens), "--parallel", "1",
				"--sleep-idle-seconds", strconv.Itoa(int(idle.Seconds())),
			}, nil
		},
		// Not an argument: every program of this user could read it there.
		Env: []string{"LLAMA_API_KEY=" + key},
		Log: filepath.Join(l.dir, "server.log"), Ready: "/health", Key: key, Within: startTime,
	})
	if err != nil {
		return nil, err
	}
	client, err := model.NewOpenAICompatible(model.OpenAICompatibleConfig{BaseURL: running.URL + "/v1", APIKey: key})
	if err != nil {
		running.Stop()
		return nil, err
	}
	started := &server{Running: running, model: item.id, client: client}
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.life.Err(); err != nil {
		running.Stop()
		return nil, err
	}
	l.server = started
	return started, nil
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
