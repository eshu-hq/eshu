// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package testutil

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
	"github.com/eshu-hq/eshu/go/internal/testutil/reporoot"
)

// AliasAffectedPackageFact builds a vulnerability.affected_package envelope
// for the shared npm fixture package of the alias-grouping tests.
func AliasAffectedPackageFact(factID, cveID, source, advisoryID string) facts.Envelope {
	return facts.Envelope{
		FactID:   factID,
		FactKind: chain.VulnerabilityAffectedPackageFactKind,
		Payload: map[string]any{
			"cve_id":       cveID,
			"advisory_id":  advisoryID,
			"source":       source,
			"package_id":   AliasGroupTestPackageID,
			"ecosystem":    "npm",
			"package_name": "parse-server",
		},
	}
}

// AliasCVEFact builds a vulnerability.cve envelope with an explicit alias
// list, so grouping tests state exactly the alias edges the test needs
// instead of inheriting the self-alias default of
// VulnerabilityCVEFactWithProvenance.
func AliasCVEFact(factID, cveID, source, advisoryID string, aliases ...string) facts.Envelope {
	raw := make([]any, 0, len(aliases))
	for _, alias := range aliases {
		raw = append(raw, alias)
	}
	return facts.Envelope{
		FactID:   factID,
		FactKind: chain.VulnerabilityCVEFactKind,
		Payload: map[string]any{
			"cve_id":      cveID,
			"advisory_id": advisoryID,
			"source":      source,
			"aliases":     raw,
		},
	}
}

// AliasGroupTestPackageID is the canonical package id for advisory alias-group fixtures (npm parse-server).
const AliasGroupTestPackageID = "npm://registry.npmjs.org/parse-server"

// AlmaCurl returns the installed-OS row for curl on an AlmaLinux host.
func AlmaCurl(release, version string) InstalledOSRow {
	return InstalledOSRow{Vendor: "alma", Release: release, Manager: "rpm", Name: "curl", Arch: "x86_64", Version: version}
}

// AlpineCurl returns the installed-OS row for curl on an Alpine host.
func AlpineCurl(release, version string) InstalledOSRow {
	return InstalledOSRow{Vendor: "alpine", Release: release, Manager: "apk", Name: "curl", Arch: "x86_64", Version: version}
}

// BookwormRow is the canonical Debian 12 OS package row for advisory fixtures.
var BookwormRow = supplychainmodel.OSPackage{Distro: "debian", DistroVersion: "12", VendorAdvisorySource: "debian"}

// ConvertedOSVFixture loads one frozen OSV converter-output fixture by key.
//
// The fixtures are frozen OSV/NVD converter output (eshu-hq/eshu#9999). The
// in-tree collector is deleted, and the satellite owns conversion now, so
// supply-chain tests cannot run the converter at test time. The JSON files
// under core/testdata/osv-converted are
// the in-tree converter's output frozen at the delete branch's base commit:
// every envelope below is byte-identical to what the helpers in this file
// produced from the live records before the delete, including the payload
// round-trip the fact store performs. The shapes stay producer-real (the
// #9848 lesson: hand-made purls hid that no OS advisory ever joined), frozen
// instead of live.
//
// A frozen key is either "file-<name>" for a live-record conversion or
// "built-<case>" for a hand-built record conversion. The ".reversed" variant
// holds the same record converted with its affected entries reversed.
func ConvertedOSVFixture(t testing.TB, key string, reverse bool) []facts.Envelope {
	t.Helper()
	path := key
	if reverse {
		path += ".reversed"
	}
	raw, err := os.ReadFile(coreTestdataPath("osv-converted", path+".json"))
	if err != nil {
		t.Fatalf("read frozen OSV fixture %s: %v", path, err)
	}
	var envelopes []facts.Envelope
	if err := json.Unmarshal(raw, &envelopes); err != nil {
		t.Fatalf("decode frozen OSV fixture %s: %v", path, err)
	}
	return envelopes
}

// DebianCurl returns the installed-OS row for curl on a Debian host.
func DebianCurl(release, version string) InstalledOSRow {
	return InstalledOSRow{Vendor: "debian", Release: release, Manager: "dpkg", Name: "curl", Arch: "amd64", Version: version}
}

// DigestVersionRow binds one installed debian curl row to a scan scope that a
// sibling analysis resolves to a digest, the shape #10057 is about: one image
// digest holding more than one installed version under one package key.
func DigestVersionRow(version, factID, scope, generation string) facts.Envelope {
	envelope := DebianCurl("12", version).Envelope()
	envelope.FactID, envelope.ScopeID, envelope.GenerationID = factID, scope, generation
	return envelope
}

// EveryOrder returns every permutation of envelopes.
func EveryOrder(envelopes []facts.Envelope) [][]facts.Envelope {
	if len(envelopes) < 2 {
		return [][]facts.Envelope{slices.Clone(envelopes)}
	}
	var out [][]facts.Envelope
	for at := range envelopes {
		rest := slices.Delete(slices.Clone(envelopes), at, at+1)
		for _, tail := range EveryOrder(rest) {
			out = append(out, append([]facts.Envelope{envelopes[at]}, tail...))
		}
	}
	return out
}

// FleetOSRow binds one vendor installed row to its own image scope and the
// sibling scanner analysis that resolves that scope to an image digest, the
// shape the fleet-wide index carries in production.
func FleetOSRow(row InstalledOSRow, scope, generation, digest string) []facts.Envelope {
	osPackage := row.Envelope()
	osPackage.FactID = "os-" + scope
	osPackage.ScopeID = scope
	osPackage.GenerationID = generation
	analysis := ScannerWorkerAnalysisFact(scope, generation, digest, "registry.example/app@"+digest)
	return []facts.Envelope{osPackage, analysis}
}

// FrozenDebianCVE is the frozen OSV fixture key for the canonical Debian CVE record.
const FrozenDebianCVE = "built-debian-cve"

// InstalledOSRow is one vendor os_package row in the producer's documented
// shape: pkg:<type>/<vendor>/<name>@<version>?arch=<arch>&distro=<vendor>-<release>.
//
// source is the installed database's Source field (the source package the
// binary was built from, for example "openssl" for "libssl3"); empty means
// the row carries no source_package key, as rows written before #9859 do.
type InstalledOSRow struct {
	Vendor, Release, Manager, Name, Arch, Version string
	Source                                        string
	// distro overrides the distro the row reports and its purl names, for a
	// derivative distribution of vendor. Empty means the vendor itself.
	Distro string
}

// Envelope builds the OS package fact envelope for this installed row.
func (r InstalledOSRow) Envelope() facts.Envelope {
	purlType := "deb"
	switch r.Manager {
	case "apk":
		purlType = "apk"
	case "rpm":
		purlType = "rpm"
	}
	distro := r.Vendor
	if r.Distro != "" {
		distro = r.Distro
	}
	purl := "pkg:" + purlType + "/" + r.Vendor + "/" + r.Name + "@" + r.Version +
		"?arch=" + r.Arch + "&distro=" + distro + "-" + r.Release
	payload := map[string]any{
		"distro":                 distro,
		"distro_version":         r.Release,
		"package_manager":        r.Manager,
		"name":                   r.Name,
		"arch":                   r.Arch,
		"repository_class":       "vendor",
		"vendor_advisory_source": r.Vendor,
		"installed_version_raw":  r.Version,
		"purl":                   purl,
	}
	if r.Source != "" {
		payload["source_package"] = r.Source
	}
	return OSPackageFact("os-"+r.Vendor+"-"+r.Name, "image://registry.example/app@sha256:9848", payload)
}

// LibsslRow is a Debian libssl3 installed row built from the openssl source
// package: the binary name differs from the source name, so only the
// source-key arm can join it (#9859).
func LibsslRow(vendor, release, version, source string) InstalledOSRow {
	return InstalledOSRow{
		Vendor:  vendor,
		Release: release,
		Manager: "dpkg",
		Name:    "libssl3",
		Arch:    "amd64",
		Version: version,
		Source:  source,
	}
}

// LoadGoldenCassetteScopeEnvelopes reads the committed vulnerability
// intelligence cassette and returns the envelopes of one scope. It decodes
// the JSON with a local struct because the cassette package imports the
// collector, which imports the reducer, which imports this package.
func LoadGoldenCassetteScopeEnvelopes(t *testing.T, scopeID string) []facts.Envelope {
	t.Helper()

	path := reporoot.Join(t, "testdata", "cassettes",
		"vulnerabilityintelligence", "supply-chain-demo.json")
	// #nosec G304 -- reads fixed committed golden cassette path in test-only helper
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read vulnerability intelligence cassette: %v", err)
	}
	var file struct {
		Scopes []struct {
			ScopeID      string    `json:"scope_id"`
			GenerationID string    `json:"generation_id"`
			ObservedAt   time.Time `json:"observed_at"`
			Facts        []struct {
				FactKind      string         `json:"fact_kind"`
				StableFactKey string         `json:"stable_fact_key"`
				Payload       map[string]any `json:"payload"`
			} `json:"facts"`
		} `json:"scopes"`
	}
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatalf("parse cassette: %v", err)
	}
	for _, scope := range file.Scopes {
		if scope.ScopeID != scopeID {
			continue
		}
		envelopes := make([]facts.Envelope, 0, len(scope.Facts))
		for _, fact := range scope.Facts {
			envelopes = append(envelopes, facts.Envelope{
				FactID:        fact.StableFactKey,
				ScopeID:       scope.ScopeID,
				GenerationID:  scope.GenerationID,
				FactKind:      fact.FactKind,
				StableFactKey: fact.StableFactKey,
				ObservedAt:    scope.ObservedAt,
				Payload:       fact.Payload,
			})
		}
		return envelopes
	}
	t.Fatalf("cassette has no scope %q", scopeID)
	return nil
}

// NVDCVEFact is the NVD record for a CVE: the sibling every distro record's
// upstream list points at. It carries no score and no package fact.
func NVDCVEFact(cveID string) facts.Envelope {
	return VulnerabilityCVEFactWithProvenance("nvd-"+cveID, cveID, "nvd", cveID, 0, "", "", "2026-10-01T00:00:00Z")
}

// OSIntroducedFixedRange builds an affected range bounded by an introduced and a fixed version.
func OSIntroducedFixedRange(introduced, fixed string) supplychainmodel.AffectedRange {
	return supplychainmodel.AffectedRange{
		Kind:   "ECOSYSTEM",
		Events: []supplychainmodel.AffectedRangeEvent{{Introduced: introduced}, {Fixed: fixed}},
	}
}

// OSPackageFact builds an OS package fact envelope from a raw payload.
func OSPackageFact(factID string, scopeID string, payload map[string]any) facts.Envelope {
	return facts.Envelope{
		FactID:   factID,
		FactKind: chain.VulnerabilityOSPackageFactKind,
		ScopeID:  scopeID,
		Payload:  payload,
	}
}

// OSVFixtureFirstEntryPURL returns the kept purl of the frozen conversion of
// one live fixture file. The merge-order pin uses it to assert the versioned
// Ubuntu shape is still what the ruling reasons about.
func OSVFixtureFirstEntryPURL(t testing.TB, key string) string {
	t.Helper()
	for _, envelope := range ConvertedOSVFixture(t, key, false) {
		if envelope.FactKind != chain.VulnerabilityAffectedPackageFactKind {
			continue
		}
		purl, _ := envelope.Payload["purl"].(string)
		return purl
	}
	t.Fatalf("no affected_package envelope in frozen fixture %s", key)
	return ""
}

// OSVFixtureUpstream returns the upstream id list of one live fixture file,
// frozen alongside the converted output. Sibling tests re-key records to
// these ids, so the ids stay visible after the live files are gone.
func OSVFixtureUpstream(t testing.TB, name string) []string {
	t.Helper()
	raw, err := os.ReadFile(coreTestdataPath("osv-converted", "_upstream.json"))
	if err != nil {
		t.Fatalf("read frozen OSV upstream index: %v", err)
	}
	var index map[string][]string
	if err := json.Unmarshal(raw, &index); err != nil {
		t.Fatalf("decode frozen OSV upstream index: %v", err)
	}
	lookup := name
	if rest, ok := strings.CutPrefix(name, "file-"); ok {
		lookup = rest + ".json"
	}
	upstream, ok := index[lookup]
	if !ok {
		t.Fatalf("no frozen upstream for %s", name)
	}
	return upstream
}

// Orderings returns the envelope orders every grouping test runs: as built,
// reversed, and three seeded shuffles. Grouping must not depend on which fact
// of a record or group arrives first.
func Orderings(envelopes []facts.Envelope) map[string][]facts.Envelope {
	reversed := slices.Clone(envelopes)
	slices.Reverse(reversed)
	out := map[string][]facts.Envelope{
		"as built": slices.Clone(envelopes),
		"reversed": reversed,
	}
	for seed := int64(1); seed <= 3; seed++ {
		shuffled := slices.Clone(envelopes)
		// #nosec G404 -- deterministic seeded shuffle for test-ordering permutations, not security
		rand.New(rand.NewSource(seed)).Shuffle(len(shuffled), func(i, j int) {
			shuffled[i], shuffled[j] = shuffled[j], shuffled[i]
		})
		out[fmt.Sprintf("shuffle %d", seed)] = shuffled
	}
	return out
}

// PackageFactIDs returns the fact ids of the given affected packages, in order.
func PackageFactIDs(pkgs []supplychainmodel.AffectedPackage) []string {
	out := make([]string, 0, len(pkgs))
	for _, pkg := range pkgs {
		out = append(out, pkg.FactID)
	}
	return out
}

// RPMOSPackageFact builds an RPM OS package fact envelope from a raw payload.
func RPMOSPackageFact(factID string, payload map[string]any) facts.Envelope {
	return OSPackageFact(factID, "image://registry.example/rhel-app@sha256:1045", payload)
}

// RetractedDLA loads the frozen DLA that lists bullseye (withdrawn at the
// converter when status is empty) and marks its cve fact with status when
// status is non-empty. It returns the envelopes and the record's two fact ids.
func RetractedDLA(t *testing.T, status string) ([]facts.Envelope, []string) {
	t.Helper()
	key := "built-dla-9999"
	if status == "" {
		key = "built-retracted-dla-withdrawn"
	}
	envelopes := ConvertedOSVFixture(t, key, false)
	var ids []string
	for at := range envelopes {
		switch envelopes[at].FactKind {
		case chain.VulnerabilityCVEFactKind:
			ids = append(ids, envelopes[at].FactID)
			if status != "" {
				envelopes[at].Payload["status"] = status
			}
		case chain.VulnerabilityAffectedPackageFactKind:
			ids = append(ids, envelopes[at].FactID)
		}
	}
	if len(ids) != 2 {
		t.Fatalf("DLA fact ids = %v, want one cve and one affected_package fact", ids)
	}
	return envelopes, ids
}

// RockyCurl returns the installed-OS row for curl on a Rocky Linux host.
func RockyCurl(release, version string) InstalledOSRow {
	return InstalledOSRow{Vendor: "rocky", Release: release, Manager: "rpm", Name: "curl", Arch: "x86_64", Version: version}
}

// UbuntuCurl returns the installed-OS row for curl on an Ubuntu host.
func UbuntuCurl(release, version string) InstalledOSRow {
	return InstalledOSRow{Vendor: "ubuntu", Release: release, Manager: "dpkg", Name: "curl", Arch: "amd64", Version: version}
}

// UpstreamEnvelopes loads the frozen distro-record fixtures for keys and
// appends an NVD sibling for each id in nvd, so each test states only what
// differs.
func UpstreamEnvelopes(t *testing.T, nvd []string, keys ...string) []facts.Envelope {
	t.Helper()
	var out []facts.Envelope
	for _, key := range keys {
		out = append(out, ConvertedOSVFixture(t, key, false)...)
	}
	for _, cveID := range nvd {
		out = append(out, NVDCVEFact(cveID))
	}
	return out
}

// VendorLineCVE is the CVE every vendor-line scenario fact names.
const VendorLineCVE = "CVE-2099-9945"

// VendorLineFact builds an affected package on one vendor release line over the given versions.
func VendorLineFact(source, purl string, versions ...string) supplychainmodel.AffectedPackage {
	return supplychainmodel.AffectedPackage{
		CVEID: "CVE-2099-9945", Source: source, AdvisoryID: "VENDOR-9945-1",
		PackageID: "os://debian/curl", Ecosystem: "os", Name: "curl", PURL: purl,
		AffectedVersions: versions, FixedVersions: []string{"1:1.0-9"},
		AffectedRanges: []supplychainmodel.AffectedRange{OSIntroducedFixedRange("0", "1:1.0-9")},
	}
}

// WithDistroLine sets the purl distro qualifier of a vendor affected_package
// fixture to line ("debian-12"), the release line the join checks (#9945). The
// fixture keeps its package_id, so identity and the join keys do not change.
func WithDistroLine(envelope facts.Envelope, line string) facts.Envelope {
	payload := make(map[string]any, len(envelope.Payload)+1)
	for key, value := range envelope.Payload {
		payload[key] = value
	}
	packageID, _ := payload["package_id"].(string)
	payload["purl"] = packageID + "?distro=" + line
	envelope.Payload = payload
	return envelope
}

// WithVendorLinePURL returns the affected_package envelope with its purl set,
// the carrier a vendor fact needs for the join to verify its release line.
func WithVendorLinePURL(envelope facts.Envelope, purl string) facts.Envelope {
	envelope.Payload["purl"] = purl
	return envelope
}
