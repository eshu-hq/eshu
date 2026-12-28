// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package scanner

// TargetKind identifies the bounded target type passed to a scanner worker.
// The strings are frozen by #8878 and asserted verbatim in
// vocabulary_test.go.
type TargetKind string

const (
	// TargetRepository scopes scanner work to one repository generation.
	TargetRepository TargetKind = "repository"
	// TargetImage scopes scanner work to one container image digest or image
	// artifact whose subject identity is carried by the analyzer source.
	TargetImage TargetKind = "image"
	// TargetArtifact scopes scanner work to one build, release, or package
	// artifact whose subject identity is carried by the analyzer source.
	TargetArtifact TargetKind = "artifact"
)
