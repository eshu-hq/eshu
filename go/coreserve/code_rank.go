// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve

import (
	"github.com/eshu-hq/eshu/go/internal/query/codemodel"
	"github.com/eshu-hq/eshu/go/internal/searchembedruntime"
)

// NewCodeHybridRankerFromEnv returns the optional find_code hybrid
// re-ranker the POST /api/v0/code/search route consults, replicating
// core's gating exactly: searchembedruntime.ConfigFromEnv selects the
// embedder without calling provider endpoints, a disabled config yields a
// literal nil ranker (the search mount then serves the lexical content
// order unchanged), and an enabled local config yields
// codemodel.NewCodeHybridRanker(true), the shipped no-egress lane core
// wires in newCoreCodeHybridRanker.
//
// Error handling diverges from core's BuildCoreRouter on purpose and stays
// fail-closed: BuildCoreRouter propagates a ConfigFromEnv error and fails
// boot, while this constructor answers nil so a satellite host with a
// misconfigured embedder keeps serving lexical order instead of a
// half-configured ranker. Hosts that must match core's fail-fast boot
// resolve the config themselves and refuse to start on error.
func NewCodeHybridRankerFromEnv(getenv func(string) string) codemodel.CodeResultReranker {
	config, err := searchembedruntime.ConfigFromEnv(getenv, nil)
	if err != nil {
		return nil
	}
	if !config.Enabled {
		return nil
	}
	return codemodel.NewCodeHybridRanker(true)
}
