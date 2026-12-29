// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package advisory

import (
	"context"
	"strings"
)

// EntityKeyPrefix is the graph entity-key prefix for advisory groups.
const EntityKeyPrefix = "advisory_group:"

// EntityKey returns the graph entity key for an advisory group ID.
func EntityKey(groupID string) string { return EntityKeyPrefix + groupID }

// GroupIDFromEntityKey parses an advisory group ID back out of an entity key.
func GroupIDFromEntityKey(key string) (string, bool) {
	if !strings.HasPrefix(key, EntityKeyPrefix) {
		return "", false
	}
	id := strings.TrimPrefix(key, EntityKeyPrefix)
	if strings.TrimSpace(id) == "" {
		return "", false
	}
	return id, true
}

// Edge is one advisory-group membership edge between a repository and a package.
type Edge struct {
	RepositoryID string
	PackageID    string
	Ecosystem    string
	PURL         string
}

// Group is one reconciled advisory group with its member edges.
type Group struct {
	ID           string
	CVEIDs       []string
	AdvisoryIDs  []string
	Edges        []Edge
	ImageDigests []string
	WorkloadIDs  []string
}

// WriteStats counts the graph mutations one advisory-group reconcile performed.
type WriteStats struct {
	NodesCreated  int
	NodesDeleted  int
	EdgesCreated  int
	EdgesDeleted  int
	PropertiesSet int
}

// WinnerRow is one winning advisory candidate row selected for projection.
type WinnerRow struct {
	RepositoryID  string
	PackageID     string
	Ecosystem     string
	PURL          string
	CVEID         string
	AdvisoryID    string
	Members       []string
	SubjectDigest string
	WorkloadIDs   []string
}

// ExactImageDigest reports whether digest is a fully pinned sha256 image digest.
func ExactImageDigest(digest string) bool {
	const prefix = "sha256:"
	if len(digest) != len(prefix)+64 || !strings.HasPrefix(digest, prefix) {
		return false
	}
	for _, r := range digest[len(prefix):] {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

// Writer reconciles advisory-group nodes and membership edges.
type Writer interface {
	ReconcileAdvisoryGroup(ctx context.Context, group Group) (WriteStats, error)
}

// ImpactWriter reconciles advisory-group impact edges to workloads.
type ImpactWriter interface {
	ReconcileAdvisoryGroupImpactEdges(ctx context.Context, group Group) (WriteStats, error)
}
