package program

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"
)

// Launch is how a version is started as a server for this PC only.
type Launch struct {
	// Args get the port it has to listen on.
	Args func(port int) ([]string, error)
	// Env is added to the environment.
	Env []string
	// Log gets what it writes. That of the run before stays beside it.
	Log string
	// Ready is an address of it that answers 200 once it works, asked with Key.
	Ready, Key string
	// Within is how long it may take until then.
	Within time.Duration
}

// Running is a version that was started.
type Running struct {
	Version string
	URL     string
	cmd     *exec.Cmd
	exited  chan struct{}
}

// Start returns once the program answers. It runs until it is stopped or the
// Program is closed, which also ends one that is still starting.
func (p *Program) Start(ctx context.Context, version string, launch Launch) (*Running, error) {
	if !p.has(version) {
		return nil, fmt.Errorf("%s %s はインストールされていません", p.Name, version)
	}
	port, err := freePort()
	if err != nil {
		return nil, err
	}
	args, err := launch.Args(port)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(launch.Log), 0o700); err != nil {
		return nil, err
	}
	_ = os.Rename(launch.Log, launch.Log+".old")
	log, err := os.OpenFile(launch.Log, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	command := exec.Command(p.Path(version), args...)
	command.Env = append(os.Environ(), launch.Env...)
	command.Stdout, command.Stderr = log, log
	err = command.Start()
	// The child has its own copy of the handle; this one would keep the file locked.
	_ = log.Close()
	if err != nil {
		return nil, fmt.Errorf("%s を起動できません: %w", p.Name, err)
	}
	running := &Running{Version: version, URL: "http://127.0.0.1:" + strconv.Itoa(port), cmd: command, exited: make(chan struct{})}
	p.mu.Lock()
	p.running[running] = true
	p.mu.Unlock()
	go func() {
		_ = command.Wait()
		p.mu.Lock()
		delete(p.running, running)
		p.mu.Unlock()
		close(running.exited)
	}()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(p.life, cancel)()
	if err := running.ready(ctx, launch); err != nil {
		running.Stop()
		return nil, fmt.Errorf("%s が使える状態になりません: %w（記録: %s）", p.Name, err, launch.Log)
	}
	// Close may have looked for it before it was there.
	if err := p.life.Err(); err != nil {
		running.Stop()
		return nil, err
	}
	return running, nil
}

func (r *Running) ready(ctx context.Context, launch Launch) error {
	ctx, cancel := context.WithTimeout(ctx, launch.Within)
	defer cancel()
	for {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, r.URL+launch.Ready, nil)
		if err != nil {
			return err
		}
		request.Header.Set("Authorization", "Bearer "+launch.Key)
		if response, err := http.DefaultClient.Do(request); err == nil {
			_ = response.Body.Close()
			if response.StatusCode == http.StatusOK {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-r.exited:
			return errors.New("起動の途中で終了しました")
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// Exited is closed once the program has ended, whoever ended it.
func (r *Running) Exited() <-chan struct{} { return r.exited }

// Stop waits until the program is gone: Windows keeps its files locked until then.
func (r *Running) Stop() {
	_ = r.cmd.Process.Kill()
	select {
	case <-r.exited:
	case <-time.After(5 * time.Second):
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
