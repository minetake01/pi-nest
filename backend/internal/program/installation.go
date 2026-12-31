package program

import (
	"context"
	"errors"
	"fmt"
)

// Installation is the one that runs. Whoever asked for it does not wait: Status
// tells how far it is.
type Installation struct {
	program *Program
	cancel  context.CancelFunc
	// item, done and total are guarded by the lock of the program.
	item        string
	done, total int64
}

// InstallationStatus is what a person sees of it.
type InstallationStatus struct {
	// Item is what is installed besides the program; empty for the program alone.
	Item string `json:"item"`
	Done int64  `json:"done"`
	// Total is zero until it is known.
	Total int64 `json:"total"`
}

// Install does the work in the background, one at a time. Why it failed stays in
// Status until the next one.
func (p *Program) Install(item string, work func(context.Context, *Installation) error) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.installation != nil {
		return errors.New("別のダウンロードが進んでいます")
	}
	ctx, cancel := context.WithCancel(p.life)
	current := &Installation{program: p, cancel: cancel, item: item}
	p.installation, p.problem = current, ""
	go func() {
		defer cancel()
		err := work(ctx, current)
		p.mu.Lock()
		defer p.mu.Unlock()
		p.installation = nil
		if err != nil && ctx.Err() == nil {
			p.problem = err.Error()
			p.log(fmt.Sprintf("install %s: %v", p.Name, err))
		}
	}()
	return nil
}

// Cancel ends the installation that runs, if there is one.
func (p *Program) Cancel() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.installation != nil {
		p.installation.cancel()
	}
}

// Installing says whether the item is being installed.
func (p *Program) Installing(item string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.installation != nil && p.installation.item == item
}

// Expect says how much there is to download in all.
func (i *Installation) Expect(total int64) {
	i.program.mu.Lock()
	defer i.program.mu.Unlock()
	i.total = total
}

// Part counts a download that follows what is done already.
func (i *Installation) Part() func(int64) {
	i.program.mu.Lock()
	defer i.program.mu.Unlock()
	before := i.done
	return func(size int64) {
		i.program.mu.Lock()
		defer i.program.mu.Unlock()
		i.done = before + size
	}
}
