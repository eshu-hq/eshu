// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package githost

import (
	"fmt"
	"hash/fnv"
	"strconv"
	"strings"

	cpubudget "github.com/eshu-hq/eshu/go/internal/contract/cpu"
)

// snapshotWorkerCount returns the number of concurrent snapshot workers.
// Reads ESHU_SNAPSHOT_WORKERS from env; defaults to min(NumCPU, 8).
// With two-lane scheduling and the large-repo semaphore, extra workers
// safely process small repos while large repos hold semaphore slots.
// The two-phase streaming design keeps per-snapshot memory at O(single_file).
func snapshotWorkerCount(getenv func(string) string) int {
	if raw := strings.TrimSpace(getenv("ESHU_SNAPSHOT_WORKERS")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			return n
		}
	}
	n := cpubudget.UsableCPUs()
	if n > 8 {
		n = 8
	}
	if n < 1 {
		n = 1
	}
	return n
}

// streamBufferSize returns the stream channel buffer size.
// Reads ESHU_STREAM_BUFFER from env; defaults to 0 (use worker count).
//
// Each buffered CollectedGeneration holds metadata and a fact channel
// reference — file bodies are re-read from disk on demand via two-phase
// streaming, so the per-slot memory cost is negligible.
func streamBufferSize(getenv func(string) string) int {
	if raw := strings.TrimSpace(getenv("ESHU_STREAM_BUFFER")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			return n
		}
	}
	return 0
}

// parseWorkerCount returns the number of concurrent file parse workers.
// Reads ESHU_PARSE_WORKERS from env; defaults to min(NumCPU, 8).
func parseWorkerCount(getenv func(string) string) int {
	if raw := strings.TrimSpace(getenv("ESHU_PARSE_WORKERS")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			return n
		}
	}
	n := cpubudget.UsableCPUs()
	if n > 8 {
		n = 8
	}
	if n < 1 {
		n = 1
	}
	return n
}

// largeRepoThreshold returns the file-count threshold above which a repository
// is classified as "large" for concurrency limiting.
// Reads ESHU_LARGE_REPO_FILE_THRESHOLD from env; defaults to 1000.
//
// Production data (895 repos, Apr 2026) shows 34 repos above 1000 files
// producing 66.8% of all facts. Repos in the 501–1000 range (40 repos)
// are busy but not memory-dangerous and benefit from full parallelism.
func largeRepoThreshold(getenv func(string) string) int {
	if raw := strings.TrimSpace(getenv("ESHU_LARGE_REPO_FILE_THRESHOLD")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			return n
		}
	}
	return 1000
}

// largeRepoMaxConcurrent returns the maximum number of large repositories that
// can be snapshotted concurrently.
// Reads ESHU_LARGE_REPO_MAX_CONCURRENT from env; defaults to 2.
//
// Tuning guide:
//
//	1 = safest for memory; only one large parse at a time
//	2 = good balance; two large repos + remaining workers on small repos
//	4 = aggressive; requires more RAM but faster on large-heavy workloads
func largeRepoMaxConcurrent(getenv func(string) string) int {
	if raw := strings.TrimSpace(getenv("ESHU_LARGE_REPO_MAX_CONCURRENT")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			return n
		}
	}
	return 2
}

func loadRepoShardConfig(getenv func(string) string) (int, int, error) {
	rawCount := strings.TrimSpace(getenv("ESHU_REPO_SHARD_COUNT"))
	rawIndex := strings.TrimSpace(getenv("ESHU_REPO_SHARD_INDEX"))
	if rawCount == "" && rawIndex == "" {
		return 1, 0, nil
	}
	count := 1
	if rawCount != "" {
		parsed, err := strconv.Atoi(rawCount)
		if err != nil || parsed < 1 {
			return 0, 0, fmt.Errorf("ESHU_REPO_SHARD_COUNT must be a positive integer")
		}
		count = parsed
	}
	index := 0
	if rawIndex != "" {
		parsed, err := strconv.Atoi(rawIndex)
		if err != nil || parsed < 0 {
			return 0, 0, fmt.Errorf("ESHU_REPO_SHARD_INDEX must be a non-negative integer")
		}
		index = parsed
	}
	if index >= count {
		return 0, 0, fmt.Errorf("ESHU_REPO_SHARD_INDEX=%d must be less than ESHU_REPO_SHARD_COUNT=%d", index, count)
	}
	return count, index, nil
}

func filterRepositoryIDsByShard(repositoryIDs []string, config RepoSyncConfig) []string {
	if config.RepoShardCount <= 1 {
		return append([]string(nil), repositoryIDs...)
	}
	filtered := make([]string, 0, len(repositoryIDs)/config.RepoShardCount+1)
	for _, repositoryID := range repositoryIDs {
		if repositoryShardForID(repositoryID, config.RepoShardCount) == config.RepoShardIndex {
			filtered = append(filtered, repositoryID)
		}
	}
	return filtered
}

func repositoryShardForID(repositoryID string, shardCount int) int {
	if shardCount <= 1 {
		return 0
	}
	hasher := fnv.New32a()
	_, _ = hasher.Write([]byte(strings.ToLower(strings.TrimSpace(repositoryID))))
	return int(hasher.Sum32() % uint32(shardCount)) // #nosec G115 -- bounded: result is in [0, shardCount-1] which is a small positive int validated by caller
}
