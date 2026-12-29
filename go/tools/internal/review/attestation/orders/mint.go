// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package orders

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/tools/internal/review/attestation"
)

// ErrMintByAgent is returned when the terminal mint runs under an agent
// harness. The ancestry signal that separates the owner from an agent guards
// the CLI mint path so an agent cannot mint through MintTerminal.
var ErrMintByAgent = errors.New("an owner order is minted by the owner in their own terminal; this process has an agent ancestor")

// MintOptions are the inputs and seams of the terminal mint.
type MintOptions struct {
	// RepoRoot names the worktree the token binds; Branch the branch it binds.
	RepoRoot string
	Branch   string
	// Note is the order, recorded as the token's note and order line.
	Note string
	// Table, Getenv, PID and Now default to the process table, os.Getenv, the
	// current pid and the wall clock. Rand defaults to crypto/rand.
	Table  attestation.ProcessTable
	Getenv func(string) string
	PID    int
	Now    func() time.Time
	Rand   io.Reader
}

// MintTerminal writes a kind=terminal owner-order token and returns it.
// It refuses when the process has an agent ancestor, and under the test-only
// force-agent override, because both classify the caller as an agent.
func MintTerminal(opts MintOptions) (Token, error) {
	if opts.Table == nil {
		opts.Table = attestation.SystemProcessTable{}
	}
	if opts.Getenv == nil {
		opts.Getenv = os.Getenv
	}
	if opts.PID == 0 {
		opts.PID = os.Getpid()
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Rand == nil {
		opts.Rand = rand.Reader
	}
	class, err := attestation.Classify(opts.Table, opts.Getenv, opts.PID)
	if err != nil {
		return Token{}, fmt.Errorf("owner order refused: %w", err)
	}
	if class.Class == attestation.ClassAgent {
		return Token{}, fmt.Errorf("%w (signal %s)", ErrMintByAgent, class.Signal)
	}
	branch, note := strings.TrimSpace(opts.Branch), strings.TrimSpace(opts.Note)
	switch {
	case branch == "":
		return Token{}, errors.New("--branch is required")
	case branch == "main" || branch == "master":
		return Token{}, fmt.Errorf("an owner order never opens %s: an agent does not push there", branch)
	case note == "":
		return Token{}, errors.New("--note is required: write the order you are giving")
	case strings.ContainsAny(note, "\r\n"):
		return Token{}, errors.New("--note must be one line")
	}
	worktree, err := attestation.WorktreeSHA256(opts.RepoRoot)
	if err != nil {
		return Token{}, fmt.Errorf("identify the worktree: %w", err)
	}
	dir, err := checkedOrderDir(opts.RepoRoot, true)
	if err != nil {
		return Token{}, err
	}
	minted := opts.Now().UTC()
	token := Token{
		Schema:         Schema,
		Kind:           tokenKindTerminal,
		OrderLine:      note,
		MintedAt:       minted.Format(orderTimeFormat),
		ExpiresAt:      minted.Add(TTL).Format(orderTimeFormat),
		Branch:         branch,
		WorktreeSHA256: worktree,
		Note:           note,
	}
	if err := writeOwnerOrder(dir, &token, opts.Rand); err != nil {
		return Token{}, err
	}
	return token, nil
}

// writeOwnerOrder publishes the token atomically and never overwrites: it
// writes <dir>/.<id>.json.tmp, then links it to <id>.json.
func writeOwnerOrder(dir string, token *Token, random io.Reader) error {
	if err := os.Chmod(dir, 0o700); err != nil { // #nosec G302 -- directory, owner only
		return fmt.Errorf("restrict owner-order directory: %w", err)
	}
	for attempt := 0; attempt < 8; attempt++ {
		var id [16]byte
		if _, err := io.ReadFull(random, id[:]); err != nil {
			return fmt.Errorf("generate token id: %w", err)
		}
		token.ID = hex.EncodeToString(id[:])
		var body bytes.Buffer
		encoder := json.NewEncoder(&body)
		encoder.SetEscapeHTML(false)
		encoder.SetIndent("", "  ")
		if err := encoder.Encode(token); err != nil {
			return fmt.Errorf("encode token: %w", err)
		}
		linked, err := publishToken(dir, token.ID, body.Bytes())
		if err != nil {
			return err
		}
		if linked {
			return nil
		}
	}
	return errors.New("could not find an unused token id")
}

// publishToken writes the temp file and links it into place. linked is false
// when the id already exists.
func publishToken(dir, id string, body []byte) (linked bool, err error) {
	tmp := filepath.Join(dir, "."+id+".json.tmp")
	final := filepath.Join(dir, id+".json")
	// #nosec G304,G703 -- paths are the owner-order directory plus a random id.
	file, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return false, fmt.Errorf("create token: %w", err)
	}
	defer func() { _ = os.Remove(tmp) }()
	if _, err := file.Write(body); err != nil {
		_ = file.Close()
		return false, fmt.Errorf("write token: %w", err)
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return false, fmt.Errorf("sync token: %w", err)
	}
	if err := file.Close(); err != nil {
		return false, fmt.Errorf("close token: %w", err)
	}
	// #nosec G703 -- both paths are the owner-order directory plus a random id.
	if err := os.Link(tmp, final); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return false, nil
		}
		return false, fmt.Errorf("publish token: %w", err)
	}
	return true, nil
}
