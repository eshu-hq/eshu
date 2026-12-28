// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package eol

import (
	"embed"
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"
)

// embedded carries the vendored endoflife.date per-product files, the
// snapshot_date of their fetch, and the curated framework/vendor catalog, so
// the read path resolves EOL status from compiled-in data and never touches
// the network.
//
//go:embed snapshots/*.json snapshots/snapshot_date frameworks/frameworks.json
var embedded embed.FS

// dateLayout is the snapshot_date and endoflife.date day format.
const dateLayout = "2006-01-02"

// RefreshWindowDays is the number of days a snapshot stays fresh. An answer
// whose snapshot is older than this reports Stale, signalling the refresh
// job has not landed a new snapshot in its window.
const RefreshWindowDays = 30

// cycle is one normalized endoflife.date or curated catalog product cycle.
// EOL is either false (rolling release, still maintained) or a YYYY-MM-DD day;
// Support holds the YYYY-MM-DD end of active support and stays empty when the
// product does not publish one.
type cycle struct {
	// Cycle is the endoflife.date or catalog cycle name, for example "20" or "1.24".
	Cycle string `json:"cycle"`
	// EOLFalse is true when the product reports "eol": false.
	EOLFalse bool `json:"eol_maintained"`
	// EOL is the end-of-life day, empty when EOLFalse or unreported.
	EOL string `json:"eol,omitempty"`
	// Support is the end-of-active-support day, empty when unreported.
	Support string `json:"support,omitempty"`
	// Unmaintained marks cycles belonging to retired or unmaintained lines.
	Unmaintained bool `json:"unmaintained,omitempty"`
	// Reason carries an optional curated explanation for this cycle.
	Reason string `json:"reason,omitempty"`

	eolNextDay     time.Time
	eolValid       bool
	supportNextDay time.Time
	supportValid   bool
	cycleMajor     int
	cycleMinor     int
	cycleHasMinor  bool
	cycleParsed    bool
}

// Snapshot is one vendored endoflife.date fetch: the UTC day it was taken
// and the normalized cycles per mapped slug.
type Snapshot struct {
	// Date is the UTC day of the fetch, YYYY-MM-DD.
	Date string `json:"snapshot_date"`
	// Products maps an endoflife.date slug to its vendored cycles.
	Products map[string][]cycle `json:"products"`
	// catalog holds curated framework/servlet-container and Java vendor
	// lifecycles loaded by LoadSnapshot.
	catalog *catalogData

	dateTime  time.Time
	dateValid bool
	loadErr   error
}

// Err returns any load error captured when retrieving this Snapshot via
// DefaultSnapshot. A non-nil error indicates the embedded snapshot or curated
// catalog failed to initialize and resolvers will return StatusUnknown.
func (s Snapshot) Err() error {
	return s.loadErr
}

// rawCycle mirrors the wire shape whose eol, support, extendedSupport and
// lts fields vary per product: eol and support are each a day, false, or
// absent. Curated catalog entries may also set unmaintained and reason.
type rawCycle struct {
	Cycle        string          `json:"cycle"`
	EOL          json.RawMessage `json:"eol"`
	Support      json.RawMessage `json:"support"`
	Unmaintained bool            `json:"unmaintained"`
	Reason       string          `json:"reason"`
}

// dayOrEmpty decodes a day-or-false-or-absent wire value to its day and parsed
// next-day boundary, or empty when it is false, absent, or not a day string.
func dayOrEmpty(raw json.RawMessage) (string, time.Time, bool) {
	if len(raw) == 0 || strings.TrimSpace(string(raw)) == "false" {
		return "", time.Time{}, false
	}
	var day string
	if err := json.Unmarshal(raw, &day); err != nil {
		return "", time.Time{}, false
	}
	parsed, err := time.Parse(dateLayout, day)
	if err != nil {
		return "", time.Time{}, false
	}
	return day, parsed.UTC().Truncate(24 * time.Hour).Add(24 * time.Hour), true
}

func parseCycleKey(s string) (major, minor int, hasMinor, ok bool) {
	majStr, minStr, hasDot := strings.Cut(s, ".")
	maj, err := strconv.Atoi(majStr)
	if err != nil {
		return 0, 0, false, false
	}
	if !hasDot {
		return maj, 0, false, true
	}
	if strings.ContainsRune(minStr, '.') {
		return 0, 0, false, false
	}
	minVal, err := strconv.Atoi(minStr)
	if err != nil {
		return 0, 0, false, false
	}
	return maj, minVal, true, true
}

// normalizeCycle keeps the fields the join needs and drops the per-product
// drift (extendedSupport, lts, pep, link). A missing eol key leaves both the
// date and the rolling flag unset, so the join reads it as unknown.
func normalizeCycle(raw rawCycle) cycle {
	support, supportNext, supportOK := dayOrEmpty(raw.Support)
	out := cycle{
		Cycle:          raw.Cycle,
		Support:        support,
		Unmaintained:   raw.Unmaintained,
		Reason:         strings.TrimSpace(raw.Reason),
		supportNextDay: supportNext,
		supportValid:   supportOK,
	}
	if maj, minVal, hasMinor, ok := parseCycleKey(raw.Cycle); ok {
		out.cycleMajor = maj
		out.cycleMinor = minVal
		out.cycleHasMinor = hasMinor
		out.cycleParsed = true
	}
	if len(raw.EOL) != 0 && strings.TrimSpace(string(raw.EOL)) == "false" {
		out.EOLFalse = true
		return out
	}
	out.EOL, out.eolNextDay, out.eolValid = dayOrEmpty(raw.EOL)
	return out
}

// ParseSnapshot normalizes one fetch: files maps an endoflife.date slug to
// its per-product JSON body, and date is the UTC day of the fetch. It fails
// on a malformed date or product body rather than vendoring data the join
// would misread.
func ParseSnapshot(files map[string][]byte, date string) (Snapshot, error) {
	parsedDate, err := time.Parse(dateLayout, date)
	if err != nil {
		return Snapshot{}, fmt.Errorf("eol: bad snapshot_date %q: %w", date, err)
	}
	sn := Snapshot{
		Date:      date,
		Products:  make(map[string][]cycle, len(files)),
		dateTime:  parsedDate.UTC().Truncate(24 * time.Hour),
		dateValid: true,
	}
	for slug, body := range files {
		var raw []rawCycle
		if err := json.Unmarshal(body, &raw); err != nil {
			return Snapshot{}, fmt.Errorf("eol: bad product JSON for %q: %w", slug, err)
		}
		cycles := make([]cycle, 0, len(raw))
		for _, r := range raw {
			cycles = append(cycles, normalizeCycle(r))
		}
		sn.Products[slug] = cycles
	}
	return sn, nil
}

// LoadSnapshot parses the snapshot and curated catalog vendored into the
// binary. The read path calls this once and reuses the Snapshot; no call in
// this package performs network I/O, which is what keeps air-gapped
// deployments identical to connected ones modulo staleness.
func LoadSnapshot() (Snapshot, error) {
	entries, err := embedded.ReadDir("snapshots")
	if err != nil {
		return Snapshot{}, fmt.Errorf("eol: read embedded snapshot: %w", err)
	}
	files := make(map[string][]byte)
	var date string
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		body, err := embedded.ReadFile("snapshots/" + entry.Name())
		if err != nil {
			return Snapshot{}, fmt.Errorf("eol: read embedded %q: %w", entry.Name(), err)
		}
		if entry.Name() == "snapshot_date" {
			date = strings.TrimSpace(string(body))
			continue
		}
		if strings.HasSuffix(entry.Name(), ".json") {
			files[strings.TrimSuffix(entry.Name(), ".json")] = body
		}
	}
	sn, err := ParseSnapshot(files, date)
	if err != nil {
		return Snapshot{}, err
	}
	catBody, err := embedded.ReadFile("frameworks/frameworks.json")
	if err != nil {
		return Snapshot{}, fmt.Errorf("eol: read embedded catalog: %w", err)
	}
	cat, err := parseCatalog(catBody)
	if err != nil {
		return Snapshot{}, err
	}
	sn.catalog = cat
	return sn, nil
}

var defaultSnapshotCache = &snapshotCache{load: LoadSnapshot}

// DefaultSnapshot returns the process-cached embedded snapshot and curated
// lifecycle catalog loaded once via sync.Once. If loading fails, Err returns
// the load error and resolvers fail closed with StatusUnknown.
func DefaultSnapshot() Snapshot {
	return defaultSnapshot()
}

// defaultSnapshot loads and caches the embedded snapshot and curated catalog
// once per process for top-level Resolve* helpers.
func defaultSnapshot() Snapshot {
	return defaultSnapshotCache.get()
}

type snapshotCache struct {
	once   sync.Once
	val    Snapshot
	err    error
	load   func() (Snapshot, error)
	logger *slog.Logger
}

func (c *snapshotCache) get() Snapshot {
	c.once.Do(func() {
		logger := c.logger
		if logger == nil {
			logger = slog.Default()
		}
		c.val, c.err = loadSnapshotWithLog(c.load, logger)
	})
	sn := c.val
	sn.loadErr = c.err
	return sn
}

func loadSnapshotWithLog(load func() (Snapshot, error), logger *slog.Logger) (Snapshot, error) {
	if logger == nil {
		logger = slog.Default()
	}
	if load == nil {
		err := fmt.Errorf("eol: snapshot loader is nil")
		logger.Error("embedded eol snapshot failed to load", "error", err)
		return Snapshot{loadErr: err}, err
	}
	sn, err := load()
	if err != nil {
		logger.Error("embedded eol snapshot failed to load", "error", err)
		return Snapshot{loadErr: err}, err
	}
	return sn, nil
}
