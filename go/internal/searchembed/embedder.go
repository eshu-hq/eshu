// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package searchembed

import "context"

// Embedder produces a fixed-dimension embedding for a piece of text.
//
// Implementations MUST be deterministic for a given input. Governed hosted
// runtime adapters that implement this port live in searchembedprovider, while
// local no-network embedders live in this package.
type Embedder interface {
	// Embed returns the embedding vector for text. The returned slice length
	// must equal Dimensions for every call.
	Embed(ctx context.Context, text string) ([]float64, error)
	// Dimensions is the fixed vector length produced by Embed.
	Dimensions() int
}
