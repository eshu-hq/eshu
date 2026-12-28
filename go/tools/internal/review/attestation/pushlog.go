// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package attestation

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// Push results and lanes written to the log.
const (
	ResultPass     = "pass"
	ResultRefused  = "refused"
	LaneReceipt    = "receipt"
	LaneDelete     = "delete"
	LaneHuman      = "human"
	LaneNoRefs     = "no-refs"
	LaneOwnerOrder = "owner-order"
	LaneMergedTag  = "merged-tag"
)

// LogEntry is one line of push-log.jsonl: one decision about one ref. The
// remote URL is deliberately not logged because it can carry credentials.
type LogEntry struct {
	Time       string         `json:"time"`
	Class      string         `json:"class"`
	Signal     string         `json:"signal"`
	Markers    []string       `json:"markers,omitempty"`
	AgentPID   int            `json:"agent_pid,omitempty"`
	AgentStart string         `json:"agent_start,omitempty"`
	Branch     string         `json:"branch"`
	SHA        string         `json:"sha"`
	Remote     string         `json:"remote"`
	Ref        string         `json:"ref"`
	Lane       string         `json:"lane"`
	Result     string         `json:"result"`
	Reason     string         `json:"reason"`
	AnchorHead string         `json:"anchor_head,omitempty"`
	Counts     map[string]int `json:"counts,omitempty"`
	Unenforced []string       `json:"unenforced,omitempty"`
	TokenID    string         `json:"token_id,omitempty"`
	TokenKind  string         `json:"token_kind,omitempty"`
}

// LogPath returns <git-common-dir>/eshu-review/push-log.jsonl. The log lives in
// the common dir so every worktree of a clone appends to one file.
func LogPath(repoRoot string) (string, error) {
	commonDir, err := GitRepo{Root: repoRoot}.Text("rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return "", err
	}
	return filepath.Join(commonDir, "eshu-review", "push-log.jsonl"), nil
}

// AppendLog adds one entry to the push log.
//
// Concurrent pushes append without a lock: the file is opened O_APPEND and each
// entry goes out in a single write call holding the whole line, so the kernel
// places it at the end of the file as one unit and two pushes cannot tear each
// other's line.
func AppendLog(repoRoot string, entry LogEntry) error {
	path, err := LogPath(repoRoot)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(entry)
	if err != nil {
		return fmt.Errorf("encode push log entry: %w", err)
	}
	raw = append(raw, '\n')
	// #nosec G703 -- path is the git common dir plus a fixed suffix.
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create push log directory: %w", err)
	}
	// #nosec G304,G703 -- path is the git common dir plus a fixed suffix.
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("open push log: %w", err)
	}
	if _, err := file.Write(raw); err != nil {
		_ = file.Close()
		return fmt.Errorf("append push log: %w", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close push log: %w", err)
	}
	return nil
}

// ReadLog returns every entry in the push log, oldest first. A missing log is
// an empty result; a line that does not parse is an error.
func ReadLog(repoRoot string) ([]LogEntry, error) {
	path, err := LogPath(repoRoot)
	if err != nil {
		return nil, err
	}
	// #nosec G304 -- path is the git common dir plus a fixed suffix.
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read push log: %w", err)
	}
	var entries []LogEntry
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		var entry LogEntry
		if err := json.Unmarshal(scanner.Bytes(), &entry); err != nil {
			return nil, fmt.Errorf("parse push log line %q: %w", scanner.Text(), err)
		}
		entries = append(entries, entry)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("scan push log: %w", err)
	}
	return entries, nil
}
