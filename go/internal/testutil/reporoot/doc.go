// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package reporoot resolves the eshu repository checkout root for tests in
// the parent go/ module without using runtime.Caller depth escapes.
//
// Resolution checks the ESHU_REPO_ROOT environment variable first, then walks
// up from os.Getwd() looking for the checkout marker set (go/go.mod,
// go/tools/go.mod, and either a specs directory or a .git entry). Callers
// should prefer MustRoot and Join in tests.
package reporoot
