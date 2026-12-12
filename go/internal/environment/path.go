// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package environment

import (
	"path/filepath"
	"strings"
)

// pathMarkers are the directory names whose immediate child directory an
// author uses to name a deployment environment: Kustomize's overlays/<env>
// and the environments/<env> and envs/<env> layouts common to Terraform,
// Terragrunt, and Helm value trees. The singular "env" is left out on
// purpose: it is also the conventional name of a Python virtualenv, whose
// children (lib, bin) are not environments.
var pathMarkers = map[string]struct{}{
	"overlays":     {},
	"environments": {},
	"envs":         {},
}

// FromPath returns the canonical environment a repository-relative path
// declares through its directory layout, or "" when it declares none.
//
// A declaration is a marker directory (overlays, environments, envs)
// followed by a directory: "argocd/api/overlays/platform-qa/deployment.yaml"
// declares platform-qa. The directory name is the evidence, so it is returned as
// the author wrote it after Canonical: aliases fold (production -> prod) and
// every other name, including account- or cluster-scoped ones such as platform-qa
// and retail-qa, passes through normalized and is never collapsed onto a shorter
// token.
//
// FromPath returns "" rather than guessing when:
//
//   - no marker directory is present (base/, charts/, modules/);
//   - the segment after a marker is the file itself, so the marker names no
//     directory ("environments/values.yaml");
//   - that segment is blank, a dot segment, or itself a marker;
//   - two declarations name different environments
//     ("environments/prod/k8s/overlays/us-east-1/..."): one of them is a
//     region, colour, or other variant, and the path alone cannot say which.
//
// The path must be relative to the repository root. The directories above a
// checkout are chosen by whoever cloned it, not by the repository's author,
// so a caller holding an absolute path must make it relative first.
func FromPath(relativePath string) string {
	parts := strings.Split(filepath.ToSlash(relativePath), "/")
	declared := ""
	for index, part := range parts {
		if _, marker := pathMarkers[part]; !marker {
			continue
		}
		// The candidate needs a segment after it, or it is the file's own
		// name rather than a directory.
		if index+2 >= len(parts) {
			continue
		}
		candidate := Canonical(parts[index+1])
		if !isDeclaredDirectoryName(candidate) {
			continue
		}
		if declared != "" && declared != candidate {
			return ""
		}
		declared = candidate
	}
	return declared
}

// isDeclaredDirectoryName reports whether a normalized path segment can name
// an environment: not blank, not a dot segment, and not another marker.
func isDeclaredDirectoryName(candidate string) bool {
	if strings.Trim(candidate, ".") == "" {
		return false
	}
	_, marker := pathMarkers[candidate]
	return !marker
}
