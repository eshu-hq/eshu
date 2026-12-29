// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package attestation

import (
	"fmt"
)

// DefaultBaseRef is the ref whose merge base with HEAD a flagless capture
// stores. The sha, not the ref, is stored so the receipt survives main moving.
const DefaultBaseRef = "origin/main"

// Capture binds the current reviewed state and writes the receipt.
func Capture(options Options) (Receipt, error) {
	options, err := options.resolveFiles()
	if err != nil {
		return Receipt{}, err
	}
	if options.Base == "" {
		base, err := defaultBase(options.RepoRoot)
		if err != nil {
			return Receipt{}, err
		}
		options.Base = base
	}
	current, err := Collect(options)
	if err != nil {
		return Receipt{}, err
	}
	if !current.WorktreeClean {
		return Receipt{}, errDirtyWorktree
	}
	if err := WriteReceipt(options.ReceiptFile, current); err != nil {
		return Receipt{}, err
	}
	return current, nil
}

// Verify recomputes the bindings stored in the receipt and returns the current
// state. A missing receipt is a *MissingReceiptError; a changed binding is a
// *MismatchError. When options.Base is empty the receipt's own base_ref is
// used, so a receipt captured with the default base keeps verifying while main
// moves.
func Verify(options Options) (Receipt, error) {
	options, err := options.resolveFiles()
	if err != nil {
		return Receipt{}, err
	}
	stored, err := ReadReceipt(options.ReceiptFile)
	if err != nil {
		return Receipt{}, err
	}
	if options.Base == "" {
		options.Base = stored.BaseRef
	}
	current, err := Collect(options)
	if err != nil {
		return Receipt{}, err
	}
	if !current.WorktreeClean {
		return current, errDirtyWorktree
	}
	if change := FirstChange(stored, current); change != nil {
		return current, change
	}
	return current, nil
}

// defaultBase resolves the merge base of origin/main and HEAD to a commit sha.
func defaultBase(repoRoot string) (string, error) {
	base, err := GitRepo{Root: repoRoot}.Text("merge-base", DefaultBaseRef, "HEAD")
	if err != nil {
		return "", fmt.Errorf("cannot resolve the default base (merge base of %s and HEAD); fetch origin or pass --base: %w", DefaultBaseRef, err)
	}
	return base, nil
}
