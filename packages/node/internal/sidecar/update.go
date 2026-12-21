package sidecar

import (
	"context"
	"errors"
	"fmt"
)

// Update applies a newer CLIProxyAPI version: download and verify, stop the
// running sidecar, start the new version, and confirm it becomes healthy. If
// the new version does not start, the previous version is restarted and kept
// as the active one.
func (m *Manager) Update(ctx context.Context, currentVersion string, current *Process) (*Process, string, error) {
	release, err := m.Latest(ctx)
	if err != nil {
		return current, currentVersion, err
	}
	if release.Version == currentVersion {
		return current, currentVersion, nil
	}
	if err := m.Install(ctx, release); err != nil {
		return current, currentVersion, err
	}

	start := m.startProcess
	if start == nil {
		start = m.Start
	}
	stop := m.stopProcess
	if stop == nil {
		stop = func(process *Process) error { return process.Stop() }
	}

	if current != nil {
		_ = stop(current)
	}
	next, err := start(ctx, release.Version)
	if err != nil {
		previous, rollbackErr := m.restartPrevious(ctx, currentVersion, start)
		if rollbackErr != nil {
			return nil, "", fmt.Errorf("CLIProxyAPI %s failed to start (%w) and rollback to %s also failed: %v", release.Version, err, currentVersion, rollbackErr)
		}
		return previous, currentVersion, fmt.Errorf("CLIProxyAPI %s failed to start, rolled back to %s: %w", release.Version, currentVersion, err)
	}
	if err := m.SaveVersion(release.Version); err != nil {
		return next, currentVersion, err
	}
	return next, release.Version, nil
}

func (m *Manager) restartPrevious(ctx context.Context, previousVersion string, start func(context.Context, string) (*Process, error)) (*Process, error) {
	if previousVersion == "" {
		return nil, errors.New("no previous version to roll back to")
	}
	if !m.Installed(previousVersion) {
		return nil, fmt.Errorf("previous CLIProxyAPI %s is not installed", previousVersion)
	}
	return start(ctx, previousVersion)
}
