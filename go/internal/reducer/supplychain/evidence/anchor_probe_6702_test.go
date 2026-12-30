// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence_test

import (
	"bytes"
	"context"
	"log/slog"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/cicdrun"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evidence"
	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
)

// TestProbe6702HistogramCountsTiers pins the probe's per-digest tier
// histogram over the live corpus shape: 19 deploying-repository rows plus
// one CI-scope build row for the pinned digest, plus one unrelated digest
// that must not leak into the counts.
func TestProbe6702HistogramCountsTiers(t *testing.T) {
	t.Parallel()

	const (
		deployRepo = "repository:r_217415d9"
		buildRepo  = "repository:r_69256c06"
		decoy      = "oci-registry://registry.example/6702-probe-app"
		other      = "sha256:67020000000000000000000000000000000000000000000000000000000000ff"
	)

	envelopes := []facts.Envelope{
		testutil.ContainerImageIdentityImpactFactWithBuildProvenance(
			"probe-ci", evidence.AnchorProbe6702Digest, decoy, buildRepo, deployRepo, buildRepo,
		),
	}
	for i := 0; i < 19; i++ {
		envelopes = append(envelopes,
			testutil.ContainerImageIdentityImpactFactWithSourceRepositoryIDs(
				"probe-deploy-"+string(rune('a'+i%26))+string(rune('a'+i/26)),
				evidence.AnchorProbe6702Digest, decoy, deployRepo,
			),
		)
	}
	envelopes = append(envelopes,
		testutil.ContainerImageIdentityImpactFactWithSourceRepositoryIDs(
			"probe-other", other, decoy, deployRepo,
		),
	)

	got := evidence.ProbeSupplyChainAnchor6702(envelopes, nil)
	if !got.DigestPresent {
		t.Fatal("digestPresent = false, want true for the pinned digest")
	}
	if got.IdentityRows != 20 {
		t.Fatalf("identityRows = %d, want 20", got.IdentityRows)
	}
	if got.TierA != 19 {
		t.Fatalf("tierA = %d, want 19", got.TierA)
	}
	if got.TierB != 1 {
		t.Fatalf("tierB = %d, want 1", got.TierB)
	}
	if got.TierC != 0 {
		t.Fatalf("tierC = %d, want 0", got.TierC)
	}
	if !got.WinnerFound {
		t.Fatal("winnerFound = false, want true")
	}
	if got.WinnerTier != 0 {
		t.Fatalf("winnerTier = %d, want 0 (tier A)", got.WinnerTier)
	}
	if got.WinnerRepository != deployRepo {
		t.Fatalf("winnerRepository = %q, want %q", got.WinnerRepository, deployRepo)
	}
}

// TestProbe6702ClassifySeparatesH1FromH2 pins the H1 vs H2 discrimination
// the instrumented gate probe exists to provide.
func TestProbe6702ClassifySeparatesH1FromH2(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name              string
		result            evidence.AnchorProbe6702Result
		floorArmed        bool
		batchProducerHits int
		want              evidence.AnchorProbe6702Class
	}{
		{
			name: "healthy pinned finding",
			result: evidence.AnchorProbe6702Result{
				DigestPresent: true, IdentityRows: 20, TierA: 19, TierB: 1,
				WinnerFound: true, WinnerTier: 0, WinnerRepository: "repository:r_217415d9",
				FindingPresent: true, FindingRepository: "repository:r_217415d9",
			},
			floorArmed: true, batchProducerHits: 20,
			want: evidence.AnchorProbe6702Healthy,
		},
		{
			name: "H1b later-stage no floor",
			result: evidence.AnchorProbe6702Result{
				DigestPresent: false, IdentityRows: 0,
				FindingPresent: true, FindingRepository: "",
			},
			floorArmed: false, batchProducerHits: 0,
			want: evidence.AnchorProbe6702H1bNoFloor,
		},
		{
			name: "H1a batch-wide disarm",
			result: evidence.AnchorProbe6702Result{
				DigestPresent: false, IdentityRows: 0,
				FindingPresent: true, FindingRepository: "",
			},
			floorArmed: true, batchProducerHits: 3,
			want: evidence.AnchorProbe6702H1aBatchDisarm,
		},
		{
			name: "H2 all rows tier C",
			result: evidence.AnchorProbe6702Result{
				DigestPresent: true, IdentityRows: 4, TierC: 4,
				WinnerFound: true, WinnerTier: 2,
				FindingPresent: true, FindingRepository: "",
			},
			floorArmed: true, batchProducerHits: 4,
			want: evidence.AnchorProbe6702H2AllTierC,
		},
		{
			name:              "probe not applicable without digest or finding",
			result:            evidence.AnchorProbe6702Result{},
			floorArmed:        false,
			batchProducerHits: 0,
			want:              evidence.AnchorProbe6702NotApplicable,
		},
		{
			name: "evidence absent while armed",
			result: evidence.AnchorProbe6702Result{
				DigestPresent: false, IdentityRows: 0,
				FindingPresent: true, FindingRepository: "",
			},
			floorArmed: true, batchProducerHits: 0,
			want: evidence.AnchorProbe6702EvidenceAbsent,
		},
		{
			name: "wrong non-empty winner",
			result: evidence.AnchorProbe6702Result{
				DigestPresent: true, IdentityRows: 20, TierA: 19, TierB: 1,
				WinnerFound: true, WinnerTier: 0, WinnerRepository: "repository:r_69256c06",
				FindingPresent: true, FindingRepository: "repository:r_69256c06",
			},
			floorArmed: true, batchProducerHits: 20,
			want: evidence.AnchorProbe6702WrongWinner,
		},
		{
			name: "rows present but winner lost outside tier C",
			result: evidence.AnchorProbe6702Result{
				DigestPresent: true, IdentityRows: 3, TierA: 2, TierB: 1,
				WinnerFound: true, WinnerTier: 0, WinnerRepository: "",
				FindingPresent: true, FindingRepository: "",
			},
			floorArmed: true, batchProducerHits: 3,
			want: evidence.AnchorProbe6702UnexpectedTier,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := evidence.ClassifyAnchorProbe6702(tc.result, tc.floorArmed, tc.batchProducerHits); got != tc.want {
				t.Fatalf("classifyAnchorProbe6702() = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestProbe6702EndToEndH2AllTierC drives probe plus classify over
// genuinely ambiguous writer output for the pinned digest: every row names
// two repositories with no build provenance, so each row is tier C and the
// anchor stays empty. This is the H2 writer-variance signature the gate
// probe must recognize, exercised through the production functions rather
// than a hand-built result.
func TestProbe6702EndToEndH2AllTierC(t *testing.T) {
	t.Parallel()

	const decoy = "oci-registry://registry.example/6702-probe-h2"
	envelopes := []facts.Envelope{
		testutil.ContainerImageIdentityImpactFactWithSourceRepositoryIDs(
			"probe-h2-1", evidence.AnchorProbe6702Digest, decoy,
			"repository:r_217415d9", "repository:r_69256c06",
		),
		testutil.ContainerImageIdentityImpactFactWithSourceRepositoryIDs(
			"probe-h2-2", evidence.AnchorProbe6702Digest, decoy,
			"repository:r_69256c06", "repository:r_217415d9",
		),
	}
	findings := []scfinding.SupplyChainImpactFinding{{
		CVEID:        evidence.AnchorProbe6702CVE,
		RepositoryID: "",
	}}
	result := evidence.ProbeSupplyChainAnchor6702(envelopes, findings)
	if result.IdentityRows != 2 || result.TierC != 2 {
		t.Fatalf("histogram = %+v, want 2 rows both tier C", result)
	}
	if got := evidence.ClassifyAnchorProbe6702(result, true, 2); got != evidence.AnchorProbe6702H2AllTierC {
		t.Fatalf("class = %q, want %q", got, evidence.AnchorProbe6702H2AllTierC)
	}
}

// TestProbe6702EndToEndH1bNoFloor drives probe plus classify over a pass
// with no pinned-digest identity evidence at all and an unarmed floor: the
// later-stage no-floor residual window from
// (#5709).
func TestProbe6702EndToEndH1bNoFloor(t *testing.T) {
	t.Parallel()

	findings := []scfinding.SupplyChainImpactFinding{{
		CVEID:         evidence.AnchorProbe6702CVE,
		RepositoryID:  "",
		SubjectDigest: evidence.AnchorProbe6702Digest,
	}}
	result := evidence.ProbeSupplyChainAnchor6702(nil, findings)
	if result.DigestPresent || result.IdentityRows != 0 {
		t.Fatalf("result = %+v, want no digest evidence", result)
	}
	if got := evidence.ClassifyAnchorProbe6702(result, false, 0); got != evidence.AnchorProbe6702H1bNoFloor {
		t.Fatalf("class = %q, want %q", got, evidence.AnchorProbe6702H1bNoFloor)
	}
}

// TestCrossScopeProducerDelta6702SumsDeltas proves the H1a discriminator:
// the batch-wide delta subtracts each producer's pre-load baseline, so a
// producer fact already sitting in the consumer's own scope does not count
// as cross-scope evidence.
func TestCrossScopeProducerDelta6702SumsDeltas(t *testing.T) {
	t.Parallel()

	before := map[reducercontract.Domain]int{
		reducercontract.DomainContainerImageIdentity: 1,
		reducercontract.DomainCICDRunCorrelation:     0,
	}
	envelopes := []facts.Envelope{
		{FactKind: reducercontract.ContainerImageIdentityFactKind},
		{FactKind: reducercontract.ContainerImageIdentityFactKind},
		{FactKind: reducercontract.ContainerImageIdentityFactKind},
		{FactKind: cicdrun.CICDRunCorrelationFactKind},
	}
	if got := evidence.CrossScopeProducerDelta6702(before, envelopes); got != 3 {
		t.Fatalf("crossScopeProducerDelta6702() = %d, want 3 (2 identity + 1 cicd)", got)
	}
	if got := evidence.CrossScopeProducerDelta6702(nil, nil); got != 0 {
		t.Fatalf("crossScopeProducerDelta6702(nil, nil) = %d, want 0", got)
	}
}

// TestEmitAnchorProbe6702Bounded proves the emission bounds: a nil logger
// never panics, a pass untouched by the pinned digest stays silent, and a
// pass carrying the pinned identity row emits the probe line with its class.
func TestEmitAnchorProbe6702Bounded(t *testing.T) {
	t.Parallel()

	intent := reducercontract.Intent{
		Domain:       reducercontract.DomainSupplyChainImpact,
		ScopeID:      "probe-scope",
		GenerationID: "probe-generation",
	}

	// Nil logger is a no-op, never a panic.
	evidence.EmitAnchorProbe6702(context.Background(), nil, intent, true, 1, false,
		[]facts.Envelope{{
			FactKind: reducercontract.ContainerImageIdentityFactKind,
			Payload:  map[string]any{"digest": evidence.AnchorProbe6702Digest},
		}}, nil)

	silent := &bytes.Buffer{}
	evidence.EmitAnchorProbe6702(context.Background(),
		slog.New(slog.NewTextHandler(silent, nil)),
		intent, false, 0, false, nil, nil)
	if silent.Len() != 0 {
		t.Fatalf("emit wrote %d bytes for an untouched pass, want silence", silent.Len())
	}

	emitted := &bytes.Buffer{}
	evidence.EmitAnchorProbe6702(context.Background(),
		slog.New(slog.NewTextHandler(emitted, nil)),
		intent, true, 1, false,
		[]facts.Envelope{
			testutil.ContainerImageIdentityImpactFactWithSourceRepositoryIDs(
				"probe-emit", evidence.AnchorProbe6702Digest,
				"oci-registry://registry.example/6702-probe-emit",
				"repository:r_217415d9",
			),
		},
		[]scfinding.SupplyChainImpactFinding{{
			CVEID:         evidence.AnchorProbe6702CVE,
			RepositoryID:  evidence.AnchorProbe6702Repository,
			SubjectDigest: evidence.AnchorProbe6702Digest,
		}})
	if got := emitted.String(); !bytes.Contains([]byte(got), []byte("supply_chain_anchor_probe_6702")) ||
		!bytes.Contains([]byte(got), []byte("probe_class=healthy")) {
		t.Fatalf("emit line = %q, want the probe message with probe_class=healthy", got)
	}
}
