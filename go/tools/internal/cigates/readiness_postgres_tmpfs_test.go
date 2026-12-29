// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cigates

import (
	"strconv"
	"strings"
	"testing"
)

// readinessPostgresTmpfsFloorBytes is the smallest tmpfs the readiness shard's
// PostgreSQL service may mount on /var/lib/postgresql. A full tmpfs stops the
// server mid-shard (PANIC: could not write to file "pg_wal/xlogtemp...": No
// space left on device) and fails every later proof in the leg (#11481).
//
// Measured on 2026-12-04 with the CI PostgreSQL 18.6 image and the default
// max_wal_size of 1 GB: shard 2 peaks at 5,093 MiB used in total, during
// TestRuntimeEnvironmentEvidenceHotDigestUsesArtifactIndexLive and its
// 1,000,199-row seed. The split between table data, WAL, and the rest of the
// cluster is not recorded here. The floor leaves about 1 GiB above that peak;
// the workflow mounts more. Raise it, with a new measurement, when a proof's
// seed grows.
const readinessPostgresTmpfsFloorBytes = 6 << 30

const readinessPostgresTmpfsMount = "--tmpfs /var/lib/postgresql:"

// checkReadinessPostgresTmpfs returns a problem unless options mounts
// /var/lib/postgresql on exactly one tmpfs with an explicit size at or above
// readinessPostgresTmpfsFloorBytes.
func checkReadinessPostgresTmpfs(options string) string {
	if strings.Count(options, readinessPostgresTmpfsMount) != 1 {
		return "postgres shard service must mount /var/lib/postgresql on exactly one tmpfs"
	}
	_, rest, _ := strings.Cut(options, readinessPostgresTmpfsMount)
	if fields := strings.Fields(rest); len(fields) > 0 {
		rest = fields[0]
	} else {
		rest = ""
	}
	var values []string
	for _, option := range strings.Split(rest, ",") {
		if value, ok := strings.CutPrefix(option, "size="); ok {
			values = append(values, value)
		}
	}
	if len(values) != 1 {
		return "postgres shard tmpfs must set an explicit size exactly once"
	}
	size, ok := parseTmpfsSize(values[0])
	if !ok {
		return "postgres shard tmpfs size " + strconv.Quote(values[0]) + " is not a byte count with an optional k, m, or g suffix"
	}
	if size < readinessPostgresTmpfsFloorBytes {
		return "postgres shard tmpfs size " + values[0] + " is below the measured floor of 6g: the 1M-row seed fills it and the server stops"
	}
	return ""
}

// parseTmpfsSize reads a tmpfs size= value: a byte count with an optional
// k, m, or g suffix (binary multiples, as tmpfs reads them). A percentage of
// host memory is refused because the shard cannot know the runner's size.
func parseTmpfsSize(value string) (int64, bool) {
	shift := 0
	switch {
	case strings.HasSuffix(value, "k"), strings.HasSuffix(value, "K"):
		shift = 10
	case strings.HasSuffix(value, "m"), strings.HasSuffix(value, "M"):
		shift = 20
	case strings.HasSuffix(value, "g"), strings.HasSuffix(value, "G"):
		shift = 30
	}
	if shift != 0 {
		value = value[:len(value)-1]
	}
	number, err := strconv.ParseInt(value, 10, 64)
	if err != nil || number <= 0 || number > (1<<62)>>shift {
		return 0, false
	}
	return number << shift, true
}

// TestReadinessPostgresTmpfsCheckCatchesPlantedSizes is the red half of the
// floor check: the pre-fix 2g mount and other unsafe shapes are refused, and
// sizes at or above the floor pass.
func TestReadinessPostgresTmpfsCheckCatchesPlantedSizes(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		options string
		ok      bool
	}{
		{"--tmpfs /var/lib/postgresql:rw,size=2g\n--shm-size=512m", false},
		{"--tmpfs /var/lib/postgresql:rw,size=6143m", false},
		{"--tmpfs /var/lib/postgresql:rw\n--shm-size=512m", false},
		{"--tmpfs /var/lib/postgresql:rw,size=50%", false},
		{"--tmpfs /var/lib/postgresql:rw,size=8g,size=2g", false},
		{"--shm-size=512m", false},
		{"--tmpfs /var/lib/postgresql:rw,size=8g\n--tmpfs /var/lib/postgresql:rw,size=8g", false},
		{"--tmpfs /var/lib/postgresql:rw,size=6g", true},
		{"--tmpfs /var/lib/postgresql:size=8192m,rw\n--shm-size=512m", true},
		{"--tmpfs /var/lib/postgresql:rw,size=8g\n--shm-size=512m", true},
	} {
		problem := checkReadinessPostgresTmpfs(tc.options)
		if (problem == "") != tc.ok {
			t.Errorf("checkReadinessPostgresTmpfs(%q) = %q, want ok=%v", tc.options, problem, tc.ok)
		}
	}
}
