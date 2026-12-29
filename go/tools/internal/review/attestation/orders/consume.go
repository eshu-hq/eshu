// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package orders

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/tools/internal/review/attestation"
)

// Checker is the production OwnerOrderChecker. It spends one unexpired
// token whose binding matches the push, and nothing else. It holds no state:
// the token directory is the only shared state, and a token is claimed by an
// atomic rename, so concurrent pushes cannot both spend one token.
type Checker struct {
	// Now reads the clock (default time.Now).
	Now func() time.Time
}

// CheckOwnerOrder looks for a token that covers this push and claims it.
func (o Checker) CheckOwnerOrder(_ context.Context, req attestation.OwnerOrderRequest) attestation.OwnerOrderVerdict {
	now := time.Now
	if o.Now != nil {
		now = o.Now
	}
	dir, err := checkedOrderDir(req.RepoRoot, false)
	if errors.Is(err, fs.ErrNotExist) {
		return attestation.OwnerOrderVerdict{Reason: ownerOrderHelp(req, "no owner order was minted for this repository")}
	}
	if err != nil {
		return attestation.OwnerOrderVerdict{Reason: ownerOrderHelp(req, fmt.Sprintf("refused the owner-order directory: %v", err))}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return attestation.OwnerOrderVerdict{Reason: ownerOrderHelp(req, fmt.Sprintf("cannot read the owner-order directory: %v", err))}
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	var skipped []string
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || strings.HasPrefix(name, ".") || !strings.HasSuffix(name, ".json") {
			continue
		}
		if !entry.Type().IsRegular() {
			skipped = append(skipped, name+": not a regular file")
			continue
		}
		token, err := readOwnerOrderToken(filepath.Join(dir, name))
		if errors.Is(err, fs.ErrNotExist) {
			continue // another push spent it between the listing and the read
		}
		if err == nil {
			err = token.validate(name, now())
		}
		if err == nil {
			err = token.binds(req)
		}
		if err != nil {
			skipped = append(skipped, name+": "+err.Error())
			continue
		}
		switch claimErr := claimOwnerOrder(dir, token.ID); {
		case claimErr == nil:
			return attestation.OwnerOrderVerdict{Passed: true, Order: token.OrderLine, TokenID: token.ID, Kind: token.Kind}
		case errors.Is(claimErr, fs.ErrNotExist):
			continue // lost the race to another push
		default:
			skipped = append(skipped, name+": "+claimErr.Error())
		}
	}
	reason := "no unexpired owner order matches this push"
	if len(skipped) > 0 {
		reason += " (" + strings.Join(skipped, "; ") + ")"
	}
	return attestation.OwnerOrderVerdict{Reason: ownerOrderHelp(req, reason)}
}

// binds reports whether the token covers this push.
func (t Token) binds(req attestation.OwnerOrderRequest) error {
	switch t.Kind {
	case tokenKindPrompt:
		for i, ancestor := range req.Chain {
			if ancestor.PID != t.HarnessPID || ancestor.Start != t.HarnessStart {
				continue
			}
			// `claude -p "push it"` run from an agent's shell mints a token for
			// the child and pushes from under it. A harness above the bound one
			// means the order did not come from the owner's own session.
			for _, outer := range req.Chain[i+1:] {
				if attestation.IsAgentExecutable(outer.Name) {
					return fmt.Errorf("the bound harness is nested under another harness (%s, pid %d); an order typed to a nested session is not the owner's", outer.Name, outer.PID)
				}
			}
			return nil
		}
		return fmt.Errorf("minted for harness pid %d (started %s), which is not an ancestor of this push", t.HarnessPID, t.HarnessStart)
	default:
		if t.Branch != req.Branch {
			return fmt.Errorf("minted for branch %s, not %s", t.Branch, req.Branch)
		}
		if t.WorktreeSHA256 != req.WorktreeSHA256 {
			return fmt.Errorf("minted for another worktree")
		}
		return nil
	}
}

func readOwnerOrderToken(path string) (Token, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return Token{}, fmt.Errorf("inspect token: %w", err)
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		return Token{}, fmt.Errorf("token is a symlink; owner orders are never read through links")
	}
	if !info.Mode().IsRegular() || info.Size() > maxTokenBytes {
		return Token{}, fmt.Errorf("not a regular token file")
	}
	file, err := openToken(path)
	if err != nil {
		return Token{}, fmt.Errorf("open token: %w", err)
	}
	defer func() { _ = file.Close() }()
	opened, err := file.Stat()
	if err != nil {
		return Token{}, fmt.Errorf("inspect opened token: %w", err)
	}
	if !os.SameFile(info, opened) {
		return Token{}, fmt.Errorf("token changed while it was opened")
	}
	raw, err := io.ReadAll(io.LimitReader(file, maxTokenBytes+1))
	if err != nil {
		return Token{}, fmt.Errorf("read token: %w", err)
	}
	if len(raw) > maxTokenBytes {
		return Token{}, fmt.Errorf("not a regular token file")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var token Token
	if err := decoder.Decode(&token); err != nil {
		return Token{}, fmt.Errorf("decode token: %w", err)
	}
	return token, nil
}

// claimOwnerOrder moves the token into used/ with one atomic rename. The rename
// that succeeds wins; a loser sees fs.ErrNotExist because the source is gone. A
// used/ entry with the same id means the file was copied back after it was
// spent, and it never counts again.
func claimOwnerOrder(dir, id string) error {
	used := filepath.Join(dir, "used")
	if err := ensureRealDir(used, true); err != nil {
		return err
	}
	dst := filepath.Join(used, id+".json")
	if _, err := os.Lstat(dst); err == nil {
		return fmt.Errorf("token %s was already spent", id)
	}
	// #nosec G703 -- both paths are the owner-order directory plus a validated id.
	if err := os.Rename(filepath.Join(dir, id+".json"), dst); err != nil {
		return fmt.Errorf("claim token: %w", err)
	}
	return nil
}

// ownerOrderHelp ends a refusal reason with how to give an order.
func ownerOrderHelp(req attestation.OwnerOrderRequest, reason string) string {
	return fmt.Sprintf("%s. An owner order is a prompt line that begins `%s` (no negation, no `?`); it covers one push for %d minutes. "+
		"Where the harness has no prompt hook, the owner runs, in their own terminal: "+
		"ci-gates review-attest owner-order --repo-root %s --branch %s --note \"%s\"",
		reason, Phrase, int(TTL.Minutes()), req.RepoRoot, req.Branch, Phrase)
}
