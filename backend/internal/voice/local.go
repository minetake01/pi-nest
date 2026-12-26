// Package voice turns speech into text on this machine, and finds the words a
// speaker is likely to use. The program and the models are not part of PiNest:
// a person downloads them when they want them.
package voice

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/minetake01/pi-nest/backend/internal/fetch"
	"github.com/minetake01/pi-nest/backend/internal/model"
)

type file struct {
	name, sha256 string
	size         int64
}

// localModel is a speech model with the files it was tested with. The first is
// the language model, the second the part that hears.
type localModel struct {
	id, name, source string
	files            [2]file
}

func (m localModel) size() int64 { return m.files[0].size + m.files[1].size }

var localModels = []localModel{
	{
		id: "qwen3-asr-1.7b", name: "Qwen3-ASR 1.7B",
		source: "https://huggingface.co/ggml-org/Qwen3-ASR-1.7B-GGUF/resolve/3b2c29585c2180452ccb14d3b6b58127f352400d/",
		files: [2]file{
			{"Qwen3-ASR-1.7B-Q8_0.gguf", "cd5f5ce9d7c9c03ff47d54d7f2726e63a39e61e3001640c5d08b6e4d3aed1e6d", 2165035232},
			{"mmproj-Qwen3-ASR-1.7B-Q8_0.gguf", "24eaf9a96fa94fe36ed0c1de68d44cccdb3f2229ee614e5b1b5bab951bc37883", 355709376},
		},
	},
	{
		id: "qwen3-asr-0.6b", name: "Qwen3-ASR 0.6B",
		source: "https://huggingface.co/ggml-org/Qwen3-ASR-0.6B-GGUF/resolve/b98bf4381df3b400b929dcaff0dc83b6dafe221b/",
		files: [2]file{
			{"Qwen3-ASR-0.6B-Q8_0.gguf", "05c9e10cecb37f6fc0cac0e786195dba82f12c15021f0b8a09473dbf3b6f090d", 804749536},
			{"mmproj-Qwen3-ASR-0.6B-Q8_0.gguf", "3b5e371a03e7d14bc1b5a66f38ff3c5eec3a99b3f96deb72b3814da9adafb16d", 214392544},
		},
	},
}

func findModel(id string) (localModel, error) {
	for _, item := range localModels {
		if item.id == id {
			return item, nil
		}
	}
	return localModel{}, fmt.Errorf("unknown local speech model %q", id)
}

// Local owns the downloaded program and models, and the running server.
type Local struct {
	dir, api, platform string
	client             *http.Client
	log                func(string)
	// Installed is told of a model that became usable.
	Installed func(id string)

	life context.Context
	end  context.CancelFunc

	mu      sync.Mutex
	latest  string
	job     *job
	problem string
	server  *server

	// serving is held while the server is started, used or replaced.
	serving sync.Mutex
}

// job is the one download that runs.
type job struct {
	model       string
	done, total int64
	cancel      context.CancelFunc
}

func Open(dir string, log func(string)) *Local {
	life, end := context.WithCancel(context.Background())
	return &Local{
		dir: dir, api: "https://api.github.com", platform: runtime.GOOS + "/" + runtime.GOARCH,
		client: &http.Client{}, log: log, life: life, end: end,
	}
}

func (l *Local) Close() {
	l.end()
	l.mu.Lock()
	running := l.server
	l.mu.Unlock()
	if running != nil {
		running.stop()
	}
}

type ModelStatus struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Size      int64  `json:"size"`
	Installed bool   `json:"installed"`
}

type JobStatus struct {
	// Model is empty while only the program is downloaded.
	Model string `json:"model"`
	Done  int64  `json:"done"`
	// Total is zero until it is known.
	Total int64 `json:"total"`
}

type Status struct {
	Supported       bool          `json:"supported"`
	Version         string        `json:"version"`
	Latest          string        `json:"latest"`
	UpdateAvailable bool          `json:"update_available"`
	Models          []ModelStatus `json:"models"`
	Job             *JobStatus    `json:"job"`
	// Problem is why the last download ended without a result.
	Problem string `json:"problem"`
}

func (l *Local) Status() Status {
	_, supported := platforms[l.platform]
	status := Status{Supported: supported, Version: l.version(), Models: []ModelStatus{}}
	for _, item := range localModels {
		status.Models = append(status.Models, ModelStatus{ID: item.id, Name: item.name, Size: item.size(), Installed: l.has(item)})
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	status.Latest, status.Problem = l.latest, l.problem
	status.UpdateAvailable = status.Version != "" && l.latest != "" && l.latest != status.Version
	if l.job != nil {
		status.Job = &JobStatus{Model: l.job.model, Done: l.job.done, Total: l.job.total}
	}
	return status
}

// Usable says whether the model can be used now.
func (l *Local) Usable(id string) error {
	item, err := findModel(id)
	if err != nil {
		return err
	}
	if l.version() == "" || !l.has(item) {
		return fmt.Errorf("%s は、まだダウンロードされていません", item.name)
	}
	return nil
}

func (l *Local) statePath() string { return filepath.Join(l.dir, "state.json") }

// version is the build in use, empty while there is none.
func (l *Local) version() string {
	var state struct {
		Version string `json:"version"`
	}
	raw, err := os.ReadFile(l.statePath())
	if err != nil || json.Unmarshal(raw, &state) != nil || state.Version == "" {
		return ""
	}
	if _, err := os.Stat(l.binary(state.Version)); err != nil {
		return ""
	}
	return state.Version
}

func (l *Local) saveVersion(build string) error {
	data, err := json.Marshal(map[string]string{"version": build})
	if err != nil {
		return err
	}
	temp := l.statePath() + ".tmp"
	if err := os.WriteFile(temp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(temp, l.statePath())
}

func (l *Local) modelPath(item file) string { return filepath.Join(l.dir, "models", item.name) }

// has trusts the name: a file gets it only after its checksum was right.
func (l *Local) has(item localModel) bool {
	for _, part := range item.files {
		if _, err := os.Stat(l.modelPath(part)); err != nil {
			return false
		}
	}
	return true
}

func (l *Local) CheckUpdate(ctx context.Context) error {
	build, err := l.latestBuild(ctx)
	if err != nil {
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.latest = build
	return nil
}

// Install downloads a model, and the program when there is none yet. Without a
// model it brings the program to its latest version. It returns at once;
// Status tells how far it is.
func (l *Local) Install(id string) error {
	if _, ok := platforms[l.platform]; !ok {
		return fmt.Errorf("llama.cpp has no build for %s", l.platform)
	}
	var item localModel
	if id != "" {
		var err error
		if item, err = findModel(id); err != nil {
			return err
		}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.job != nil {
		return errors.New("別のダウンロードが進んでいます")
	}
	ctx, cancel := context.WithCancel(l.life)
	current := &job{model: id, cancel: cancel}
	l.job, l.problem = current, ""
	go func() {
		defer cancel()
		err := l.install(ctx, item, current)
		cancelled := ctx.Err() != nil
		l.mu.Lock()
		l.job = nil
		if err != nil && !cancelled {
			l.problem = err.Error()
			l.log(fmt.Sprintf("[voice] install: %v", err))
		}
		l.mu.Unlock()
		if err == nil && id != "" && l.Installed != nil {
			l.Installed(id)
		}
	}()
	return nil
}

func (l *Local) Cancel() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.job != nil {
		l.job.cancel()
	}
}

func (l *Local) install(ctx context.Context, item localModel, current *job) error {
	build := l.version()
	var program *asset
	if build == "" || item.id == "" {
		if err := l.CheckUpdate(ctx); err != nil {
			return err
		}
		l.mu.Lock()
		latest := l.latest
		l.mu.Unlock()
		if latest != build {
			found, err := l.assetOf(ctx, latest)
			if err != nil {
				return err
			}
			build, program = latest, &found
		}
	}
	missing := []file{}
	total := int64(0)
	if item.id != "" {
		for _, part := range item.files {
			if _, err := os.Stat(l.modelPath(part)); err != nil {
				missing = append(missing, part)
				total += part.size
			}
		}
	}
	if program != nil {
		total += program.Size
	}
	l.mu.Lock()
	current.total = total
	l.mu.Unlock()

	before := int64(0)
	download := func(url, path, digest string, size int64) error {
		err := fetch.File(ctx, l.client, url, path, digest, func(got int64) {
			l.mu.Lock()
			current.done = before + got
			l.mu.Unlock()
		})
		before += size
		return err
	}
	if program != nil {
		archive := filepath.Join(l.dir, program.Name)
		if err := download(program.URL, archive, program.Digest[len("sha256:"):], program.Size); err != nil {
			return err
		}
		defer os.Remove(archive)
		if err := l.unpack(archive, build); err != nil {
			return err
		}
		if err := l.adopt(ctx, build); err != nil {
			return err
		}
	}
	for _, part := range missing {
		if err := download(item.source+part.name, l.modelPath(part), part.sha256, part.size); err != nil {
			return err
		}
	}
	return nil
}

// adopt goes over to a build once it has shown that it can serve a model that
// is here. The build before stays in use when it cannot.
func (l *Local) adopt(ctx context.Context, build string) error {
	l.serving.Lock()
	defer l.serving.Unlock()
	old := l.version()
	if old != "" {
		for _, item := range localModels {
			if !l.has(item) {
				continue
			}
			l.stopServer()
			_, err := l.start(ctx, build, item)
			l.stopServer()
			if err != nil {
				_ = os.RemoveAll(filepath.Dir(l.binary(build)))
				return fmt.Errorf("llama.cpp %s が起動しないため、%s を使い続けます: %w", build, old, err)
			}
			break
		}
	}
	if err := l.saveVersion(build); err != nil {
		return err
	}
	if old != "" && old != build {
		if err := os.RemoveAll(filepath.Dir(l.binary(old))); err != nil {
			l.log(fmt.Sprintf("[voice] remove llama.cpp %s: %v", old, err))
		}
	}
	return nil
}

// Remove deletes a model, with what an interrupted download left of it.
func (l *Local) Remove(id string) error {
	item, err := findModel(id)
	if err != nil {
		return err
	}
	l.mu.Lock()
	busy := l.job != nil && l.job.model == id
	l.mu.Unlock()
	if busy {
		return errors.New("ダウンロードを中止してから削除してください")
	}
	l.serving.Lock()
	defer l.serving.Unlock()
	if running := l.running(); running != nil && running.model == id {
		l.stopServer()
	}
	for _, part := range item.files {
		for _, path := range []string{l.modelPath(part), l.modelPath(part) + ".part"} {
			if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
	}
	return nil
}

// Transcribe implements model.Transcriber with the model the request names.
func (l *Local) Transcribe(ctx context.Context, request model.TranscriptionRequest) (string, error) {
	l.serving.Lock()
	defer l.serving.Unlock()
	return l.transcribe(ctx, request)
}

func (l *Local) transcribe(ctx context.Context, request model.TranscriptionRequest) (string, error) {
	if err := l.Usable(request.Model); err != nil {
		return "", err
	}
	running := l.running()
	if running == nil || running.model != request.Model {
		l.stopServer()
		item, err := findModel(request.Model)
		if err != nil {
			return "", err
		}
		if running, err = l.start(ctx, l.version(), item); err != nil {
			return "", err
		}
	}
	text, err := running.client.Transcribe(ctx, request)
	running.used = time.Now()
	return text, err
}

// Prepare loads the model while the person still speaks. The server gives its
// memory back when it is idle, and only a request wakes it.
func (l *Local) Prepare(ctx context.Context, id string) error {
	l.serving.Lock()
	defer l.serving.Unlock()
	if running := l.running(); running != nil && running.model == id && time.Since(running.used) < idle-time.Minute {
		return nil
	}
	_, err := l.transcribe(ctx, model.TranscriptionRequest{Model: id, Audio: silence(), Terms: []model.Term{{Text: "PiNest"}}})
	return err
}
