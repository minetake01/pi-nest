package shell

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/minetake01/pod-harness/backend/internal/domain"
)

func TestEverySystemHasItsShell(t *testing.T) {
	for goos, want := range map[string]string{"windows": "pwsh", "darwin": "zsh", "linux": "bash"} {
		if got := For(domain.HostOS(goos)); got != want {
			t.Errorf("the shell of %s is %s, want %s", goos, got, want)
		}
	}
}

func TestACommandIsRunToItsEnd(t *testing.T) {
	name, show, hang := For(domain.HostOS(runtime.GOOS)), `echo "日本語 $WORD"; exit 3`, "sleep 60"
	if name == Pwsh {
		show, hang = `"日本語 $env:WORD"; exit 3`, "Start-Sleep 60"
	}
	output, err := Run(context.Background(), name, t.TempDir(), show, "WORD=here")
	if err == nil || !strings.Contains(string(output), "日本語 here") {
		t.Errorf("output = %q, %v", output, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	started := time.Now()
	if _, err := Run(ctx, name, t.TempDir(), hang); !errors.Is(err, context.DeadlineExceeded) || time.Since(started) > 20*time.Second {
		t.Errorf("a command that hangs ended after %s: %v", time.Since(started), err)
	}
}
