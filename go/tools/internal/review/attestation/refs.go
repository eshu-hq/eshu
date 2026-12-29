// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package attestation

import (
	"bufio"
	"fmt"
	"io"
	"strings"
)

// RefUpdate is one line of git's pre-push stdin:
// <local ref> <local sha> <remote ref> <remote sha>.
type RefUpdate struct {
	LocalRef  string
	LocalSHA  string
	RemoteRef string
	RemoteSHA string
}

// IsDelete reports whether the update removes the remote ref.
func (r RefUpdate) IsDelete() bool {
	return r.LocalSHA != "" && strings.Trim(r.LocalSHA, "0") == ""
}

// ParseRefUpdates reads git's native pre-push stdin protocol. Like pre-commit,
// it splits each line from the right so the local ref may carry spaces.
func ParseRefUpdates(r io.Reader) ([]RefUpdate, error) {
	var updates []RefUpdate
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 4 {
			return updates, fmt.Errorf("malformed pre-push line %q: want <local ref> <local sha> <remote ref> <remote sha>", line)
		}
		n := len(fields)
		updates = append(updates, RefUpdate{
			LocalRef:  strings.Join(fields[:n-3], " "),
			LocalSHA:  fields[n-3],
			RemoteRef: fields[n-2],
			RemoteSHA: fields[n-1],
		})
	}
	if err := scanner.Err(); err != nil {
		return updates, fmt.Errorf("read pre-push stdin: %w", err)
	}
	return updates, nil
}

// refVerdict is the outcome of the ref rules for one update.
type refVerdict struct {
	// done is true when the rules alone decided: pass with lane, or refusal.
	done   bool
	pass   bool
	lane   string
	reason string
}

// checkRefRules applies the agent ref rules in order. A verdict with done false
// means the ref is a branch update bound to HEAD and needs a receipt.
func checkRefRules(g GitRepo, ref RefUpdate) refVerdict {
	switch {
	case ref.RemoteRef == "refs/heads/main" || ref.RemoteRef == "refs/heads/master":
		// Checked before the delete rule: an agent may not delete the trunk either.
		return refVerdict{done: true, reason: fmt.Sprintf("an agent never pushes to or deletes %s; changes land through a pull request", ref.RemoteRef)}
	case strings.HasPrefix(ref.RemoteRef, "refs/tags/"):
		// Checked before the delete rule, like the trunk.
		return checkTag(g, ref)
	case ref.IsDelete():
		return refVerdict{done: true, pass: true, lane: LaneDelete, reason: "delete carries no content"}
	case !strings.HasPrefix(ref.RemoteRef, "refs/heads/"):
		return refVerdict{done: true, reason: fmt.Sprintf("ref %q is in an unknown namespace; agent pushes may only update refs/heads/<branch>", ref.RemoteRef)}
	}
	branch, err := g.Branch()
	if err != nil {
		return refVerdict{done: true, reason: fmt.Sprintf("cannot bind the push to a branch: %v", err)}
	}
	head, err := g.Text("rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return refVerdict{done: true, reason: fmt.Sprintf("cannot resolve HEAD: %v", err)}
	}
	if !strings.EqualFold(ref.LocalSHA, head) {
		return refVerdict{done: true, reason: fmt.Sprintf("pushed sha %s is not HEAD (%s); the receipt binds HEAD, so push the checked-out commit", ShortHash(ref.LocalSHA), ShortHash(head))}
	}
	if want := "refs/heads/" + branch; ref.RemoteRef != want {
		return refVerdict{done: true, reason: fmt.Sprintf("remote ref %s is not %s; an agent push updates the branch it has checked out", ref.RemoteRef, want)}
	}
	return refVerdict{}
}

// mergedTagBase is the ref a tag's commit must already be on. Eshu releases
// are cut from main, and a commit on main went through review and CI.
const mergedTagBase = "refs/remotes/origin/main"

// checkTag decides an agent tag push. A v* tag starts the image and binary
// publish workflows and an sdk/go tag is permanent in the Go module proxy, so
// an agent may only create a tag whose commit is already on origin/main. A
// tag delete or move is refused: a published tag is permanent.
func checkTag(g GitRepo, ref RefUpdate) refVerdict {
	if ref.IsDelete() {
		return refVerdict{done: true, reason: fmt.Sprintf("an agent never deletes a tag (%s); a published tag is permanent", ref.RemoteRef)}
	}
	if strings.Trim(ref.RemoteSHA, "0") != "" {
		return refVerdict{done: true, reason: fmt.Sprintf("an agent never moves a tag (%s already points at %s); a published tag is permanent", ref.RemoteRef, ShortHash(ref.RemoteSHA))}
	}
	commit, err := g.Text("rev-parse", "--verify", "--quiet", ref.LocalSHA+"^{commit}")
	if err != nil {
		return refVerdict{done: true, reason: fmt.Sprintf("cannot resolve the commit of tag %s: %v", ref.RemoteRef, err)}
	}
	if _, err := g.Text("rev-parse", "--verify", "--quiet", mergedTagBase); err != nil {
		return refVerdict{done: true, reason: fmt.Sprintf("cannot check tag %s: %s is missing; run git fetch origin main", ref.RemoteRef, mergedTagBase)}
	}
	onMain, err := g.IsAncestor(commit, mergedTagBase)
	if err != nil {
		return refVerdict{done: true, reason: fmt.Sprintf("cannot check tag %s against %s: %v", ref.RemoteRef, mergedTagBase, err)}
	}
	if !onMain {
		return refVerdict{done: true, reason: fmt.Sprintf("tag %s points at %s, which is not on %s; an agent tags only merged commits (run git fetch origin main if it just merged)", ref.RemoteRef, ShortHash(commit), mergedTagBase)}
	}
	return refVerdict{done: true, pass: true, lane: LaneMergedTag, reason: fmt.Sprintf("tag commit %s is on %s", ShortHash(commit), mergedTagBase)}
}
