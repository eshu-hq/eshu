// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package call

// PartitionKeyVersion prefixes the code-call refresh partition keys
// (WholeScopePartitionKey and the file-scoped refresh keys); an unscoped
// per-edge intent is keyed by its caller->callee pair instead. Bump it when the
// refresh key derivation changes so old and new keys never collide.
const PartitionKeyVersion = "code-calls:v1"

// FilePartitionKeyPrefix returns the durable prefix used by
// file-scoped code-call projection partition keys.
func FilePartitionKeyPrefix() string {
	return PartitionKeyVersion + ":files:"
}
