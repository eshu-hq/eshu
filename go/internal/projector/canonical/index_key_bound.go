// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package canonical

import "github.com/eshu-hq/eshu/go/internal/graph"

// MaxIndexedKeyBytes is the largest UTF-8 byte length the canonical write
// admits for the string part of one graph index key. It is
// graph.MaxIndexKeyBytes, whose doc carries the measured Neo4j limits (#7058).
const MaxIndexedKeyBytes = graph.MaxIndexKeyBytes
