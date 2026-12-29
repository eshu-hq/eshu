// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package supply is a path namespace, not a package with behavior. It exists
// because "supplychain" is a glued compound (docs/internal/naming.md rule 3)
// and splits into nested directories rather than staying glued. Its single
// child, impact/, declares the supply-chain impact snapshot DTOs; see
// impact/doc.go and impact/README.md for what it groups.
package supply
