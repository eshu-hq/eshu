// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package advisory

import (
	"context"
	"strings"
)

const EntityKeyPrefix = "advisory_group:"

func EntityKey(groupID string) string { return EntityKeyPrefix + groupID }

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

type Edge struct {
	RepositoryID string
	PackageID    string
	Ecosystem    string
	PURL         string
}

type Group struct {
	ID           string
	CVEIDs       []string
	AdvisoryIDs  []string
	Edges        []Edge
	ImageDigests []string
	WorkloadIDs  []string
}

type WriteStats struct {
	NodesCreated  int
	NodesDeleted  int
	EdgesCreated  int
	EdgesDeleted  int
	PropertiesSet int
}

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

type Writer interface {
	ReconcileAdvisoryGroup(ctx context.Context, group Group) (WriteStats, error)
}

type ImpactWriter interface {
	ReconcileAdvisoryGroupImpactEdges(ctx context.Context, group Group) (WriteStats, error)
}
