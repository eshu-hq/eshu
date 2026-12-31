// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package stack

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Process manages one background service subprocess and its captured log file.
type Process struct {
	Name    string
	LogPath string

	cmd      *exec.Cmd
	logFile  *os.File
	done     chan error
	stopOnce sync.Once
}

// StartProcess launches binary with args and env, redirecting stdout and stderr
// to logPath.
func StartProcess(name, binary string, args, env []string, logPath string) (*Process, error) {
	if err := os.MkdirAll(filepath.Dir(logPath), 0o750); err != nil {
		return nil, fmt.Errorf("create log dir for %s: %w", name, err)
	}
	// #nosec G304 -- logPath is generated inside the run's scratch directory.
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open log file %q: %w", logPath, err)
	}

	// #nosec G204 -- binary is compiled internally by BuildBinaries.
	cmd := exec.Command(binary, args...)
	cmd.Env = env
	cmd.Stdout = logFile
	cmd.Stderr = logFile

	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		return nil, fmt.Errorf("start %s (%s): %w", name, binary, err)
	}

	p := &Process{
		Name:    name,
		LogPath: logPath,
		cmd:     cmd,
		logFile: logFile,
		done:    make(chan error, 1),
	}
	go func() {
		err := cmd.Wait()
		_ = logFile.Close()
		p.done <- err
		close(p.done)
	}()
	return p, nil
}

// Alive reports whether the subprocess has not yet exited.
func (p *Process) Alive() bool {
	if p == nil {
		return false
	}
	select {
	case <-p.done:
		return false
	default:
		return true
	}
}

// Kill sends SIGKILL to the subprocess and waits for it to be reaped.
func (p *Process) Kill() error {
	if p == nil {
		return nil
	}
	var killErr error
	p.stopOnce.Do(func() {
		if p.cmd.Process != nil {
			if err := p.cmd.Process.Signal(syscall.SIGKILL); err != nil && !errors.Is(err, os.ErrProcessDone) {
				killErr = fmt.Errorf("kill %s: %w", p.Name, err)
			}
		}
		<-p.done
	})
	return killErr
}

// Stop sends SIGTERM and falls back to SIGKILL after a short grace period.
func (p *Process) Stop() error {
	if p == nil {
		return nil
	}
	var stopErr error
	p.stopOnce.Do(func() {
		if p.cmd.Process != nil {
			if err := p.cmd.Process.Signal(syscall.SIGTERM); err != nil && !errors.Is(err, os.ErrProcessDone) {
				stopErr = fmt.Errorf("terminate %s: %w", p.Name, err)
			}
		}
		select {
		case <-p.done:
		case <-time.After(5 * time.Second):
			if p.cmd.Process != nil {
				_ = p.cmd.Process.Signal(syscall.SIGKILL)
			}
			<-p.done
		}
	})
	return stopErr
}

// TailLog returns up to the last maxLines lines from the process's log file.
func (p *Process) TailLog(maxLines int) string {
	if p == nil || p.LogPath == "" {
		return ""
	}
	// #nosec G304 -- LogPath is owned by this Process inside the run's scratch directory.
	raw, err := os.ReadFile(p.LogPath)
	if err != nil {
		return fmt.Sprintf("(failed to read %s: %v)", p.LogPath, err)
	}
	lines := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
	if maxLines > 0 && len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	return strings.Join(lines, "\n")
}
