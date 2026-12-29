// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate

import (
	"sort"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/advisory"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
)

const

// supplyChainAliasRecordCap bounds the aliases one record may carry. A
// record naming more is quarantined: singleton, no edges, still
// aliasable. A DSA that bundled its CVEs as aliases instead of upstream
// edges trips this cap, which is the point (upstream is the bulletin
// edge; aliases are the identity edge).
supplyChainAliasRecordCap = 5

const

// supplyChainAliasGroupCap bounds the member ids of one component. A
// larger component is quarantined: every member falls back to its
// per-record key with a counted marker. A group id over a partial
// component is a wrong stable key, so the pass never emits one.
supplyChainAliasGroupCap = 32

// SupplyChainMissingAdvisoryGroupRecordCap defines a supply-chain domain constant in the evaluate package.
const

// supplyChainMissingAdvisoryGroupRecordCap marks a finding whose record
// exceeded the per-record alias cap.
SupplyChainMissingAdvisoryGroupRecordCap = "advisory group record alias cap exceeded"

// SupplyChainMissingAdvisoryGroupSizeCap defines a supply-chain domain constant in the evaluate package.
const

// supplyChainMissingAdvisoryGroupSizeCap marks a finding whose component
// exceeded the component size cap.
SupplyChainMissingAdvisoryGroupSizeCap = "advisory group component size cap exceeded"

// AliasGroupResultGrouped defines a supply-chain domain constant in the evaluate package.
const

// aliasGroupResultGrouped: the record joined a multi-record component
// and is indexed under the component's group id.
AliasGroupResultGrouped = "grouped"

// AliasGroupResultUngrouped defines a supply-chain domain constant in the evaluate package.
const

// aliasGroupResultUngrouped: the record's component is its own
// singleton, so its key is unchanged.
AliasGroupResultUngrouped = "ungrouped"

// AliasGroupResultRecordCap defines a supply-chain domain constant in the evaluate package.
const

// aliasGroupResultRecordCap: the record exceeded the alias cap and
// keeps its per-record key with a marker.
AliasGroupResultRecordCap = "quarantined_record_cap"

const

// aliasGroupResultGroupCap: the record's component exceeded the size
// cap and every member keeps its per-record key with a marker.
aliasGroupResultGroupCap = "quarantined_group_cap"

const

// aliasGroupResultDenied: the record or an alias target is deny-listed
// and the record is dropped entirely.
aliasGroupResultDenied = "denied"

// AliasAdvisoryGroupsSubSignal defines a supply-chain domain constant in the evaluate package.
const

// Success-log sub-signal names for the alias grouping split. They sum the
// counter over passes, so an operator without a metrics backend sees whether
// alias edges group records on this pass at all.

AliasAdvisoryGroupsSubSignal = "advisory_groups"

// AliasAdvisoryGroupsQuarantinedSubSignal defines a supply-chain domain constant in the evaluate package.
const AliasAdvisoryGroupsQuarantinedSubSignal = "advisory_groups_quarantined"

// SupplyChainAliasGroupConfigFromLists builds the pass config from the
// handler's operator lists. Empty lists stay nil maps; membership tests
// read them read-only.
func SupplyChainAliasGroupConfigFromLists(allow, deny []string) advisory.SupplyChainAliasGroupConfig {
	return advisory.SupplyChainAliasGroupConfig{Allow: aliasGroupStringSet(allow), Deny: aliasGroupStringSet(deny)}
}

func aliasGroupStringSet(values []string) map[string]struct{} {
	if len(values) == 0 {
		return nil
	}
	out := make(map[string]struct{}, len(values))
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			out[trimmed] = struct{}{}
		}
	}
	return out
}

// SupplyChainAliasGroupKey is one cell of the alias grouping counter.
type SupplyChainAliasGroupKey struct {
	Result string
}

// SupplyChainAliasGroup is the pass outcome for one index key: either a
// grouped component (members plus enrichment provenance) or a quarantined
// singleton (marker, no members).
type SupplyChainAliasGroup struct {
	// id is the component's group id: lowest CVE else lowest advisory id.
	Id string
	// members is the sorted member-id set of the component, nil unless the
	// component grouped (item 3.3/3.4 input).
	Members []string
	// grouped reports a multi-record component or a component joined by a
	// non-self alias edge. Only grouped findings carry members.
	grouped bool
	// missingEvidence is the quarantine marker for fallback findings, ""
	// on grouped and ungrouped keys.
	MissingEvidence string
	// epssSource names the member CVE id that supplied the group's highest
	// EPSS probability, "" when no member CVE carries one.
	epssSource string
	// kevSource names a member CVE id in KEV, "" when no member is in KEV.
	kevSource string
}

// SupplyChainAliasGroupStats is what the grouping pass leaves on the index
// for the pass's counters and success-log sub-signals.
type SupplyChainAliasGroupStats struct {
	// cells counts examined records by result.
	Cells map[SupplyChainAliasGroupKey]int
	// groups counts grouped components.
	groups int
	// sizes holds one member count per grouped component for the
	// group-size histogram.
	sizes []int
	// compute is the pass wall time for the duration histogram.
	compute time.Duration
}

// aliasGroupUnionFind is a path-compressed, union-by-rank disjoint set over
// interned integer ids. Callers intern each advisory and CVE id once, so
// the hot union/find loop pays slice indexes instead of string hashing.
type aliasGroupUnionFind struct {
	parent []int
	rank   []int8
}

func (u *aliasGroupUnionFind) add() int {
	id := len(u.parent)
	u.parent = append(u.parent, id)
	u.rank = append(u.rank, 0)
	return id
}

func (u *aliasGroupUnionFind) find(id int) int {
	root := id
	for u.parent[root] != root {
		root = u.parent[root]
	}
	for u.parent[id] != root {
		u.parent[id], id = root, u.parent[id]
	}
	return root
}

func (u *aliasGroupUnionFind) union(a, b int) {
	ra, rb := u.find(a), u.find(b)
	if ra == rb {
		return
	}
	if u.rank[ra] < u.rank[rb] {
		ra, rb = rb, ra
	}
	u.parent[rb] = ra
	if u.rank[ra] == u.rank[rb] {
		u.rank[ra]++
	}
}

// LowestAdvisoryGroupID returns the group id for a component's member ids:
// the lowest CVE id, else the lowest advisory id, compared in Go byte order
// (so CVE-2021-9999 sorts after CVE-2021-10000; any SQL min() over the same
// set must pin COLLATE "C" or defer to this computation).
func LowestAdvisoryGroupID(members []string) string {
	var cve, other string
	for _, id := range members {
		if _, ok := advisory.UpstreamCVEKey(id); ok {
			if cve == "" || id < cve {
				cve = id
			}
			continue
		}
		if other == "" || id < other {
			other = id
		}
	}
	if cve != "" {
		return cve
	}
	return other
}

// aliasGroupRecord is one advisory record (all native observations sharing an
// AdvisoryID) as the grouping pass sees it. outcome carries the record's
// fate once classified; cveIDs keeps the pre-relabel keys, which the
// package/product move reads as the pairing set.
type aliasGroupRecord struct {
	advisoryID string
	cveIDs     []string
	aliases    []string
	withdrawn  bool
	allowed    bool
	outcome    aliasRecordOutcome
}

// GroupOSAdvisoriesByAlias unions native advisory records over symmetric
// aliases edges and rekeys grouped records to their component's group id.
// Quarantined records keep per-record keys with markers; denied records are
// dropped; a disabled pass (truncated load) skips multi-record graph unioning
// but still applies the deny list (#11111) and rekeys single-CVE records to
// their sole canonical CVE (#11103).
func GroupOSAdvisoriesByAlias(index *SupplyChainImpactIndex, config advisory.SupplyChainAliasGroupConfig) {
	started := time.Now()
	stats := SupplyChainAliasGroupStats{Cells: map[SupplyChainAliasGroupKey]int{}}
	defer func() {
		stats.compute = time.Since(started)
		index.AliasStats = stats
	}()
	if len(index.Cves) == 0 {
		return
	}
	records := aliasGroupRecords(index.Cves, config)
	// Cut-load passes skip full alias-graph unioning, apply the deny list, and
	// still rekey single-CVE records to their canonical CVE (#11103).
	if config.Disabled || len(records) == 0 {
		applyAliasDenyOnly(index, records, config, &stats)
		rekeySingleCVERecordsOnCutLoad(index, records, config, &stats)
		return
	}
	// Intern each id once: the union loop below then pays slice indexes
	// instead of string hashing. ids[internal] round-trips back to the id
	// string for the component and group steps.
	ids := make([]string, 0, 2*len(records))
	internal := make(map[string]int, 2*len(records))
	sets := &aliasGroupUnionFind{
		parent: make([]int, 0, 2*len(records)),
		rank:   make([]int8, 0, 2*len(records)),
	}
	// intern assigns each id the next set index and grows the set with it,
	// so every interned id is a live node even when it carries no edge
	// (quarantined and withdrawn records intern but never union).
	intern := func(id string) int {
		if n, ok := internal[id]; ok {
			return n
		}
		n := sets.add()
		ids = append(ids, id)
		internal[id] = n
		return n
	}
	quarantinedRecord := make(map[string]bool, len(records))
	for _, record := range records {
		if aliasRecordDenied(record, config) {
			continue
		}
		anchor := intern(record.advisoryID)
		for _, id := range record.cveIDs {
			if id != "" {
				intern(id)
			}
		}
		if len(record.aliases) > supplyChainAliasRecordCap && !record.allowed {
			quarantinedRecord[record.advisoryID] = true
			continue
		}
		if record.withdrawn {
			continue
		}
		for _, id := range record.cveIDs {
			if id == "" {
				continue
			}
			sets.union(anchor, internal[id])
		}
		// No deny check here: aliasRecordDenied above already skipped every
		// record naming a listed id, so no listed id reaches this union.
		for _, alias := range record.aliases {
			sets.union(anchor, intern(alias))
		}
	}
	components := make(map[int][]string, len(ids))
	for n, id := range ids {
		root := sets.find(n)
		components[root] = append(components[root], id)
	}
	recordRoot := make(map[string]int, len(records))
	for _, record := range records {
		if aliasRecordDenied(record, config) {
			continue
		}
		recordRoot[record.advisoryID] = sets.find(internal[record.advisoryID])
	}
	groupID := make(map[int]string, len(components))
	groupAllowed := make(map[int]bool, len(components))
	for root, members := range components {
		sort.Strings(members)
		components[root] = members
		groupID[root] = LowestAdvisoryGroupID(members)
		for _, id := range members {
			if _, ok := config.Allow[id]; ok {
				groupAllowed[root] = true
				break
			}
		}
	}
	quarantinedGroup := make(map[int]bool, len(components))
	for root, members := range components {
		if len(members) > supplyChainAliasGroupCap && !groupAllowed[root] {
			quarantinedGroup[root] = true
		}
	}
	applyAliasGroups(index, records, recordRoot, components, groupID, quarantinedGroup, quarantinedRecord, config, &stats)
}

// aliasRecordDenied reports whether a deny-listed id names the record: its
// advisory id, any of its CVE ids, or any of its aliases. A record naming a
// listed id drops entirely, so an alias edge to a listed id denies the
// record that carries it and never reaches the union below.
func aliasRecordDenied(record aliasGroupRecord, config advisory.SupplyChainAliasGroupConfig) bool {
	if _, ok := config.Deny[record.advisoryID]; ok {
		return true
	}
	for _, id := range record.cveIDs {
		if _, ok := config.Deny[id]; ok {
			return true
		}
	}
	for _, alias := range record.aliases {
		if _, ok := config.Deny[alias]; ok {
			return true
		}
	}
	return false
}

// aliasObservationDenied reports whether a recordless native observation
// (empty AdvisoryID, so aliasGroupRecords built no record for it) names a
// deny-listed id itself: its CVE id or any of its aliases. The deny sweep
// keeps recordless observations by default and consults this for the ones
// it must still drop.
func aliasObservationDenied(cve supplychainmodel.ImpactCVE, config advisory.SupplyChainAliasGroupConfig) bool {
	if cve.CVEID != "" {
		if _, denied := config.Deny[cve.CVEID]; denied {
			return true
		}
	}
	for _, alias := range cve.Aliases {
		if _, denied := config.Deny[alias]; denied {
			return true
		}
	}
	return false
}

// aliasGroupRecords folds native observations into advisory records keyed by
// AdvisoryID. Upstream copies contribute no alias edges, so one DSA can never
// bridge the CVEs it covers into one component through its own copies.
func aliasGroupRecords(cves []supplychainmodel.ImpactCVE, config advisory.SupplyChainAliasGroupConfig) []aliasGroupRecord {
	// Index into records, not pointers: taking a new address per observation
	// escapes to the heap on every record.
	byAdvisory := make(map[string]int, len(cves))
	records := make([]aliasGroupRecord, 0, len(cves))
	for i := range cves {
		cve := &cves[i]
		if cve.UpstreamCopy || cve.AdvisoryID == "" {
			continue
		}
		idx, ok := byAdvisory[cve.AdvisoryID]
		if !ok {
			records = append(records, aliasGroupRecord{advisoryID: cve.AdvisoryID, withdrawn: true})
			idx = len(records) - 1
			byAdvisory[cve.AdvisoryID] = idx
		}
		if cve.CVEID != "" && !aliasGroupContainsString(records[idx].cveIDs, cve.CVEID) {
			records[idx].cveIDs = append(records[idx].cveIDs, cve.CVEID)
		}
		for _, alias := range cve.Aliases {
			if alias != "" && !aliasGroupContainsString(records[idx].aliases, alias) {
				records[idx].aliases = append(records[idx].aliases, alias)
			}
		}
		if !advisory.ImpactCVERetracted(*cve) {
			records[idx].withdrawn = false
		}
		if _, ok := config.Allow[cve.AdvisoryID]; ok {
			records[idx].allowed = true
		}
		if _, ok := config.Allow[cve.CVEID]; ok {
			records[idx].allowed = true
		}
		// An allow-listed alias exempts the record from the record cap
		// like any other listed member id: the pass config promises the
		// exemption "when any member id is listed", and aliases are member
		// ids once unioned.
		for _, alias := range cve.Aliases {
			if _, ok := config.Allow[alias]; ok {
				records[idx].allowed = true
				break
			}
		}
	}
	return records
}

func aliasGroupContainsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
