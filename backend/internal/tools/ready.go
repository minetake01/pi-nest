package tools

import (
	"os"
	"os/exec"
	"sync"
)

// maxReadyShells is how many shells of one turn wait at the same time.
const maxReadyShells = 4

// ReadyShells are the shells of one turn that were started before their commands
// were known, because the start takes longer than most commands. A shell that
// waits has been given nothing to run: it gets its command when the call is
// executed, which is after its approval. Each runs one command.
type ReadyShells struct {
	mu      sync.Mutex
	waiting []chan *startedShell
	closed  bool
}

// add starts one more shell beside the caller, unless enough of them wait.
func (r *ReadyShells) add(start func() (*startedShell, error)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || len(r.waiting) == maxReadyShells {
		return
	}
	ready := make(chan *startedShell, 1)
	r.waiting = append(r.waiting, ready)
	go func() {
		// If this fails, the call starts its own shell and reports what is wrong.
		shell, _ := start()
		ready <- shell
	}()
}

// take hands over the shell that has waited longest, or nil.
func (r *ReadyShells) take() *startedShell {
	if r == nil {
		return nil
	}
	for {
		r.mu.Lock()
		if len(r.waiting) == 0 {
			r.mu.Unlock()
			return nil
		}
		ready := r.waiting[0]
		r.waiting = r.waiting[1:]
		r.mu.Unlock()
		shell := <-ready
		if shell == nil {
			continue
		}
		select {
		case <-shell.done:
			// Something ended it while it waited.
			shell.forget()
		default:
			return shell
		}
	}
}

// Close ends the shells that got no command.
func (r *ReadyShells) Close() {
	r.mu.Lock()
	waiting := r.waiting
	r.waiting, r.closed = nil, true
	r.mu.Unlock()
	for _, ready := range waiting {
		if shell := <-ready; shell != nil {
			// It has started nothing that would have to end with it.
			_ = shell.cmd.Process.Kill()
			<-shell.done
			shell.forget()
		}
	}
}

// startedShell is a shell that runs its command, or waits for it.
type startedShell struct {
	cmd    *exec.Cmd
	output *os.File
	// done gets the end of the process, once.
	done chan error
	// commands leads to a shell that waits; nil when it has its command.
	commands *os.File
}

// forget removes what a shell leaves that ended without a command.
func (s *startedShell) forget() {
	s.commands.Close()
	s.output.Close()
	os.Remove(s.output.Name())
}
