// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package materializededges

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/incident"
	"github.com/eshu-hq/eshu/go/internal/replay/cassette"
	incidentwriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer/incident"
	"github.com/eshu-hq/eshu/go/tools/internal/ifa"
)

// incidentRoutingEvidenceFamily is the materialized-edge family key this
// guard asserts (#6228), matching the key registered in the multi-type
// direct table (cypher/edge/materialized) and the domain
// `eshu-ifa assert-edges -domain <family>` addresses.
const incidentRoutingEvidenceFamily = "incident_routing_evidence"

// incidentRoutingEvidenceExpectedEdgesRelPath is the family's hand-derived
// expected-edge fixture, repoRoot-anchored.
const incidentRoutingEvidenceExpectedEdgesRelPath = "go/tools/internal/ifa/testdata/incidentroutingevidence/ifa-incident-routing-evidence-family-expected-edges.json"

// incidentRoutingEvidenceTerraformFixtureName is the PagerDuty module source
// fixture committed beside the expected-edge fixture. Its SHA-256 digest is
// checked against incidentRoutingEvidenceRecordedFixtureName on every run.
const incidentRoutingEvidenceTerraformFixtureName = "pagerduty.tf"

// incidentRoutingEvidenceRecordedFixtureName is the canonical lockstep JSON
// fixture recorded by `eshu-collector-git-satellite record -file` for
// pagerduty.tf. Keeping it beside pagerduty.tf lets cmd/ifa remain pure Go
// (zero CGO/tree-sitter/internal/parser imports) while failing closed if
// pagerduty.tf drifts without regeneration.
const incidentRoutingEvidenceRecordedFixtureName = "pagerduty.recorded.json"

// recordedParserFileFixture is the canonical lockstep JSON envelope produced
// by the pinned `eshu-collector-git-satellite` binary.
//
// Lockstep regeneration contract:
//   - Owner: PR author modifying any recorded source fixture or bumping the
//     pinned `eshu-collector-git` satellite version.
//   - Triggers: any byte edit to `go/tools/internal/ifa/testdata/incidentroutingevidence/pagerduty.tf`,
//     any byte edit to `go/tools/internal/ifa/testdata/rationale/python/**/*.py`, or
//     any bump to the pinned `eshu-collector-git` release (which carries the
//     pinned `eshu-parser` version).
//   - Command:
//     `eshu-collector-git-satellite record -file <abs-source> -repo-root <abs-root> -out <abs-out>`
//   - Verification cadence: `loadRecordedParserFileFixture` enforces fail-closed
//     `source_sha256` lockstep on every `go test` and CI run; live parity against
//     the satellite binary runs whenever the pinned `eshu-collector-git` release
//     is bumped or a fixture source is updated.
type recordedParserFileFixture struct {
	SchemaVersion string         `json:"schema_version"`
	SourceFile    string         `json:"source_file"`
	SourceSHA256  string         `json:"source_sha256"`
	Language      string         `json:"language"`
	Payload       map[string]any `json:"payload"`
}

// incidentRoutingEvidenceExpectedEdgesPath joins repoRoot onto the family's
// expected-edge fixture.
func incidentRoutingEvidenceExpectedEdgesPath(repoRoot string) string {
	return filepath.Join(repoRoot, incidentRoutingEvidenceExpectedEdgesRelPath)
}

// resolveIncidentRoutingEvidenceMaterializedEdges is
// incident_routing_evidence's named vacuity guard (#6228).
//
// Unlike every sibling guard, the Odù carries facts only: the declared
// PagerDuty half is content-entity metadata, never a fact envelope, so no
// Odù could carry it. The guard derives Declared by verifying the SHA-256
// lockstep digest of the committed pagerduty.tf source against its sibling
// pagerduty.recorded.json fixture (recorded by eshu-collector-git-satellite
// using the pinned eshu-parser), reading the recorded pagerduty_declarations
// rows, and decoding each through the production reducer/incident seam — never
// a hand-built IncidentRoutingEvidenceInput. The builder, the extractor, and
// the slot-to-relationship-type map are all production code, so the fixture
// proves the seam the handler runs while keeping cmd/ifa pure Go.
//
// A quarantined fact is fatal rather than skipped, for the same reason as
// every sibling guard: a fixture that stopped decoding against the incident
// payload contracts cannot prove the set it names, and the surviving facts
// would understate its own claim.
func resolveIncidentRoutingEvidenceMaterializedEdges(odu ifa.Odu, expectedEdgesPath string) (bool, string) {
	expected, registry, problem := loadDirectFamilyExpectedEdges(
		expectedEdgesPath, incidentRoutingEvidenceFamily, odu.Name,
	)
	if problem != "" {
		return false, problem
	}

	if len(odu.Facts) == 0 {
		return false, fmt.Sprintf("odù %q: carries no facts", odu.Name)
	}
	declared, problem := incidentRoutingEvidenceDeclaredFromTerraformFixture(expectedEdgesPath)
	if problem != "" {
		return false, fmt.Sprintf("odù %q: %s", odu.Name, problem)
	}
	// Stamp the replay fact_ids the live drive assigns: the reducer keys
	// incident-routing evidence identity off the envelope fact_id, and the
	// drive derives it per envelope as DeriveFactID over scope, generation,
	// and stable fact key (committed cassettes carry no fact_id field, so
	// the drive always takes that branch). Proving the fixture's literal
	// fact names instead would certify an edge set no live drive
	// reproduces -- the literal-vs-canonical identity gap the #6228 live
	// leaf exists to close. Cloned, never mutated in place: catalog Odù
	// facts are immutable inputs shared across every guard that resolves
	// this Odù.
	inputs, quarantined, err := incident.BuildIncidentRoutingEvidenceInputs(
		incident.IncidentRoutingRawEvidence{Facts: incidentRoutingEvidenceStampedFacts(odu), Declared: declared},
	)
	if err != nil {
		return false, fmt.Sprintf("odù %q: BuildIncidentRoutingEvidenceInputs failed: %v", odu.Name, err)
	}
	if len(quarantined) > 0 {
		return false, fmt.Sprintf("odù %q: %d fact(s) quarantined by the decoder; the fixture no longer validates against the incident payload contracts, so any edge set derived from the survivors understates what it claims to prove", odu.Name, len(quarantined))
	}
	if len(inputs) == 0 {
		return false, fmt.Sprintf("odù %q: BuildIncidentRoutingEvidenceInputs produced zero incident packets; this fixture cannot prove anything", odu.Name)
	}

	var rows []map[string]any
	for _, input := range inputs {
		inputRows, _ := incident.ExtractIncidentRoutingEvidenceRows(input)
		rows = append(rows, inputRows...)
	}
	if len(rows) == 0 {
		return false, fmt.Sprintf("odù %q: ExtractIncidentRoutingEvidenceRows produced zero routing rows; without Declared convergence (or with a tombstone swallowing the packet) this fixture proves nothing", odu.Name)
	}

	actual, problem := incidentRoutingEvidenceRowsToExpectedEdges(rows, registry)
	if problem != "" {
		return false, fmt.Sprintf("odù %q: %s", odu.Name, problem)
	}
	if mismatch := compareDirectFamilyExpectedEdges(odu.Name, incidentRoutingEvidenceFamily, expected, actual); mismatch != "" {
		return false, mismatch
	}
	return true, fmt.Sprintf(
		"odù %q: production builder plus extractor reproduces the expected %d-edge incident-routing set exactly across all %d registry type(s) and %d fact envelope(s); the tombstoned applied fact produced no spurious row",
		odu.Name, len(expected), len(registry), len(odu.Facts),
	)
}

// incidentRoutingEvidenceStampedFacts clones the Odù's envelopes with the
// replay fact_id stamped on each, in order. The stamp is the same
// cassette.DeriveFactID derivation the drive applies to every cassette fact,
// so the builder decodes the same evidence identity the live load carries.
// The tombstoned envelope is stamped too and still skipped: the builder
// continues tombstones before decoding, so the stamp cannot resurrect it.
func incidentRoutingEvidenceStampedFacts(odu ifa.Odu) []facts.Envelope {
	stamped := make([]facts.Envelope, 0, len(odu.Facts))
	for _, env := range odu.Facts {
		clone := env
		clone.FactID = cassette.DeriveFactID(env.ScopeID, env.GenerationID, env.StableFactKey)
		stamped = append(stamped, clone)
	}
	return stamped
}

// incidentRoutingEvidenceDeclaredFromTerraformFixture verifies the committed
// pagerduty.tf source against its sibling pagerduty.recorded.json lockstep
// fixture (recorded via `eshu-collector-git-satellite record -file`) and
// decodes every recorded pagerduty_declarations row through the production
// reducer/incident seam.
//
// The recorded parser row feeds the decode as its metadata map directly.
// Production strips reserved keys (name, line_number, lang, ...) into entity
// columns before persisting metadata, but the decode reads only non-reserved
// keys, so the stripped and unstripped maps decode identically — passing the
// row through avoids duplicating the collector's reserved-key set as a second
// copy that could drift. The entity identity (row name) and start line come
// from the same row, exactly as the content-entity projection reads them;
// only the database-assigned entity id and the repository scope
// (repo/relative path) are fixture literals, hand-set at the RawEvidence
// loader-output seam per the accepted practice in
// routing_materialization_test.go.
func incidentRoutingEvidenceDeclaredFromTerraformFixture(
	expectedEdgesPath string,
) ([]incident.IncidentRoutingDeclaredEvidence, string) {
	fixtureDir := filepath.Dir(expectedEdgesPath)
	fixturePath := filepath.Join(fixtureDir, incidentRoutingEvidenceTerraformFixtureName)
	recordedPath := filepath.Join(fixtureDir, incidentRoutingEvidenceRecordedFixtureName)

	payload, problem := loadRecordedParserFileFixture(fixturePath, recordedPath)
	if problem != "" {
		return nil, problem
	}

	rows, ok := recordedPayloadMapSlice(payload["pagerduty_declarations"])
	if !ok {
		return nil, fmt.Sprintf("recorded terraform fixture %s carries malformed pagerduty_declarations payload", recordedPath)
	}
	if len(rows) == 0 {
		return nil, fmt.Sprintf("recorded terraform fixture %s produced zero pagerduty_declarations rows; without a declaration the guard can only prove the empty set", recordedPath)
	}
	declared := make([]incident.IncidentRoutingDeclaredEvidence, 0, len(rows))
	for index, row := range rows {
		entityName, _ := row["name"].(string)
		if strings.TrimSpace(entityName) == "" {
			return nil, fmt.Sprintf("recorded terraform fixture %s row %d carries no entity name", recordedPath, index)
		}
		declared = append(declared, incident.DecodeIncidentRoutingDeclaredEvidence(
			"declared-entity-6228",
			"repo-observability",
			"pagerduty/main.tf",
			entityName,
			recordedRowStartLine(row),
			row,
		))
	}
	return declared, ""
}

// loadRecordedParserFileFixture verifies that sourcePath's raw bytes match the
// recorded fixture's source_sha256 digest and returns the recorded parser
// payload. Any missing file, invalid JSON, unsupported schema_version, missing
// payload, or digest mismatch fails closed with a regeneration hint naming
// `eshu-collector-git-satellite record -file ... -out ...`.
func loadRecordedParserFileFixture(sourcePath, recordedPath string) (map[string]any, string) {
	sourceBytes, err := os.ReadFile(sourcePath) // #nosec G304 -- repo-anchored fixture path.
	if err != nil {
		return nil, fmt.Sprintf("read fixture source %s: %v", sourcePath, err)
	}
	sum := sha256.Sum256(sourceBytes)
	actualSHA := hex.EncodeToString(sum[:])

	recordedBytes, err := os.ReadFile(recordedPath) // #nosec G304 -- sibling recorded fixture path.
	if err != nil {
		return nil, fmt.Sprintf(
			"read recorded parser fixture %s: %v (regenerate with: eshu-collector-git-satellite record -file %s -repo-root <abs-root> -out %s)",
			recordedPath, err, sourcePath, recordedPath,
		)
	}

	var fixture recordedParserFileFixture
	if err := json.Unmarshal(recordedBytes, &fixture); err != nil {
		return nil, fmt.Sprintf("decode recorded parser fixture %s: %v", recordedPath, err)
	}
	if fixture.SchemaVersion != "1" {
		return nil, fmt.Sprintf("recorded parser fixture %s has unsupported schema_version %q, want %q", recordedPath, fixture.SchemaVersion, "1")
	}
	wantSHA := strings.ToLower(strings.TrimSpace(fixture.SourceSHA256))
	if wantSHA == "" {
		return nil, fmt.Sprintf("recorded parser fixture %s is missing source_sha256", recordedPath)
	}
	if actualSHA != wantSHA {
		return nil, fmt.Sprintf(
			"recorded parser fixture %s source_sha256 mismatch for %s: got sha256 %s, want %s (regenerate with: eshu-collector-git-satellite record -file %s -repo-root <abs-root> -out %s)",
			recordedPath, sourcePath, actualSHA, wantSHA, sourcePath, recordedPath,
		)
	}
	if len(fixture.Payload) == 0 {
		return nil, fmt.Sprintf("recorded parser fixture %s carries an empty payload", recordedPath)
	}
	return fixture.Payload, ""
}

// recordedPayloadMapSlice converts a JSON-decoded payload slice ([]any of
// map[string]any, or already-typed []map[string]any) into []map[string]any.
// Returns ok=false if raw is non-nil and not a slice of objects.
func recordedPayloadMapSlice(raw any) ([]map[string]any, bool) {
	if raw == nil {
		return nil, true
	}
	switch items := raw.(type) {
	case []map[string]any:
		return items, true
	case []any:
		rows := make([]map[string]any, 0, len(items))
		for _, item := range items {
			row, ok := item.(map[string]any)
			if !ok {
				return nil, false
			}
			rows = append(rows, row)
		}
		return rows, true
	default:
		return nil, false
	}
}

// recordedRowStartLine reads a recorded parser row's line_number in whatever
// numeric form the decoded row carries it.
func recordedRowStartLine(row map[string]any) int {
	switch line := row["line_number"].(type) {
	case int:
		return line
	case int64:
		return int(line)
	case float64:
		return int(line)
	default:
		return 0
	}
}

// incidentRoutingEvidenceRowsToExpectedEdges converts the extractor's rows
// one-for-one into the edge identity the write template MERGEs: the incident
// node uid as source, the routing row uid as target, and the relationship
// type through the writer's own slot-to-type registry — the same map the
// write path screens each row against, so a slot the writer would reject
// fails here instead of materializing.
//
// slot, source_class, and truth_label are SET on the relationship after the
// MERGE, deliberately outside the relationship key, and are asserted here as
// mutable properties so a row that stopped carrying its slot cannot pass on
// endpoint identity alone. scope_id, generation_id, and evidence_source are
// stamped by the WRITER from per-run intent arguments, not carried on the
// extractor's rows, so no static set can pin them; their stamping is covered
// by the cypher writer unit test asserting the annotated row contents.
func incidentRoutingEvidenceRowsToExpectedEdges(
	rows []map[string]any,
	registry map[string]struct{},
) ([]ExpectedEdge, string) {
	slotTypes := incidentwriter.IncidentRoutingEvidenceRelationshipTypes()
	edges := make([]ExpectedEdge, 0, len(rows))
	for index, row := range rows {
		slot, _ := row["slot"].(string)
		relType, ok := slotTypes[slot]
		if !ok {
			return nil, fmt.Sprintf(
				"extractor row %d carries slot %q, which the writer's closed slot vocabulary does not contain; the write path would reject it rather than materialize it",
				index, slot,
			)
		}
		if _, ok := registry[relType]; !ok {
			return nil, fmt.Sprintf(
				"slot %q maps to relationship type %q, which the family's registered edge-type set does not contain; the fixture cannot sanction an edge the registry disowns",
				slot, relType,
			)
		}
		source, _ := row["incident_uid"].(string)
		target, _ := row["uid"].(string)
		slotProp, _ := row["slot"].(string)
		sourceClass, _ := row["source_class"].(string)
		truthLabel, _ := row["truth_label"].(string)
		if strings.TrimSpace(source) == "" || strings.TrimSpace(target) == "" ||
			strings.TrimSpace(slotProp) == "" || strings.TrimSpace(sourceClass) == "" ||
			strings.TrimSpace(truthLabel) == "" {
			return nil, fmt.Sprintf(
				"extractor row %d is missing an edge identity or asserted property: %#v",
				index, row,
			)
		}
		edges = append(edges, ExpectedEdge{
			RelationshipType: relType,
			SourceEntityID:   source,
			TargetEntityID:   target,
			Properties: map[string]string{
				"slot":         slotProp,
				"source_class": sourceClass,
				"truth_label":  truthLabel,
			},
		})
	}
	return edges, ""
}
