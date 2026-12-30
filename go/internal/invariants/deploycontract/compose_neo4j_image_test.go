// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package deploycontract

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
)

// The patterns below extract the Neo4j pins from their three declaration
// sites. neo4jDigestPattern accepts both "repo@sha256:..." and
// "repo:tag@sha256:..." because the CI mirror ref is tag-less while the
// Compose default carries the Docker Hub tag.
var (
	tierNeo4jImagePattern  = regexp.MustCompile(`(?m)^NEO4J_IMAGE="([^"\s]+)"[ \t]*(?:#.*)?$`)
	gateNeo4jImagePattern  = regexp.MustCompile(`(?m)^[ \t]+NEO4J_IMAGE:[ \t]*(\S+)[ \t]*(?:#.*)?$`)
	neo4jDigestPattern     = regexp.MustCompile(`^[^@\s]+@sha256:([0-9a-f]{64})$`)
	neo4jComposeEnvPattern = "${NEO4J_IMAGE:-"
)

// validateNeo4jLockstep checks the two #10309 invariants over raw refs so
// mutant subtests can perturb each side without touching the checkout: the
// tier and B-7 refs are equal whole-string, and the 64-hex sha256 digests of
// all three refs are valid and equal. Whole-ref equality against Compose is
// deliberately not asserted: Compose defaults to Docker Hub
// "neo4j:2026-community@sha256:..." while tier and B-7 use the GHCR mirror,
// so only the digest is shared.
func validateNeo4jLockstep(tierRef, gateRef, composeRef string) error {
	if tierRef != gateRef {
		return fmt.Errorf("replay tier NEO4J_IMAGE %q differs from golden-corpus-gate NEO4J_IMAGE %q", tierRef, gateRef)
	}
	named := []struct {
		label, ref string
	}{
		{"replay tier scripts/verify-replay-tier.sh", tierRef},
		{".github/workflows/golden-corpus-gate.yml", gateRef},
		{"compose/docker-compose.neo4j.yml default", composeRef},
	}
	var digest string
	for _, side := range named {
		match := neo4jDigestPattern.FindStringSubmatch(side.ref)
		if match == nil {
			return fmt.Errorf("%s image %q has no full 64-hex sha256 digest", side.label, side.ref)
		}
		if digest == "" {
			digest = match[1]
			continue
		}
		if match[1] != digest {
			return fmt.Errorf("%s image %q digest sha256:%s differs from replay tier digest sha256:%s", side.label, side.ref, match[1], digest)
		}
	}
	return nil
}

// extractNeo4jPin pulls the single pinned Neo4j ref out of one source
// document, returning an error when the active declaration is missing (for
// example commented out) or duplicated.
func extractNeo4jPin(label, content string, pattern *regexp.Regexp) (string, error) {
	matches := pattern.FindAllStringSubmatch(content, -1)
	if len(matches) != 1 {
		return "", fmt.Errorf("%s carries %d active NEO4J_IMAGE pins, want exactly 1", label, len(matches))
	}
	return matches[0][1], nil
}

// unwrapComposeNeo4jDefault extracts the default ref from a Compose image
// expression of the form "${NEO4J_IMAGE:-<default>}".
func unwrapComposeNeo4jDefault(rawImage string) (string, error) {
	if !strings.HasPrefix(rawImage, neo4jComposeEnvPattern) || !strings.HasSuffix(rawImage, "}") {
		return "", fmt.Errorf("docker-compose.neo4j.yml neo4j image = %q, want ${NEO4J_IMAGE:-<default>} form", rawImage)
	}
	return strings.TrimSuffix(strings.TrimPrefix(rawImage, neo4jComposeEnvPattern), "}"), nil
}

// TestNeo4jReplayTierMatchesComposeAndGoldenCorpusGate binds the replay tier,
// the B-7 golden-corpus Neo4j leg, and the Compose Neo4j default to one
// digest (#10309). Nothing kept the tier on the B-7 mirror before this test,
// so a pin bump in one file could silently change which engine replays.
func TestNeo4jReplayTierMatchesComposeAndGoldenCorpusGate(t *testing.T) {
	t.Parallel()

	tierScript := readRepositoryFile(t, "../../../..", "scripts/verify-replay-tier.sh")
	tierRef, err := extractNeo4jPin("scripts/verify-replay-tier.sh", tierScript, tierNeo4jImagePattern)
	if err != nil {
		t.Fatal(err)
	}

	gateWorkflow := readRepositoryFile(t, "../../../..", ".github/workflows/golden-corpus-gate.yml")
	gateRef, err := extractNeo4jPin(".github/workflows/golden-corpus-gate.yml", gateWorkflow, gateNeo4jImagePattern)
	if err != nil {
		t.Fatal(err)
	}

	compose := readComposeDocument(t, "docker-compose.neo4j.yml")
	composeRef, err := unwrapComposeNeo4jDefault(requireComposeService(t, compose, "neo4j").Image)
	if err != nil {
		t.Fatal(err)
	}

	if err := validateNeo4jLockstep(tierRef, gateRef, composeRef); err != nil {
		t.Fatal(err)
	}
}

// TestNeo4jLockstepRejectsPerturbedPin proves each side and parser of the
// lockstep is load-bearing: perturbing any digest, repository, real file pin,
// commented/duplicate declaration, empty-repo digest, or Compose wrapper fails.
func TestNeo4jLockstepRejectsPerturbedPin(t *testing.T) {
	t.Parallel()

	const goodDigest = "eabfbb042bdaca2fd5e1950db1329b22c794eee80f0eacc4e7a729d44b2e863f"
	const otherDigest = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	tier := "ghcr.io/eshu-hq/ci-neo4j-community@sha256:" + goodDigest
	compose := "neo4j:2026-community@sha256:" + goodDigest
	for _, tc := range []struct {
		name, tierRef, gateRef, composeRef, wantErr string
	}{
		{name: "clean lockstep", tierRef: tier, gateRef: tier, composeRef: compose},
		{name: "tier digest perturbed", tierRef: "ghcr.io/eshu-hq/ci-neo4j-community@sha256:" + otherDigest, gateRef: tier, composeRef: compose, wantErr: "differs from golden-corpus-gate"},
		{name: "tier repository differs from gate", tierRef: "ghcr.io/eshu-hq/other-neo4j@sha256:" + goodDigest, gateRef: tier, composeRef: compose, wantErr: "differs from golden-corpus-gate"},
		{name: "gate digest perturbed", tierRef: tier, gateRef: "ghcr.io/eshu-hq/ci-neo4j-community@sha256:" + otherDigest, composeRef: compose, wantErr: "differs from golden-corpus-gate"},
		{name: "compose digest perturbed", tierRef: tier, gateRef: tier, composeRef: "neo4j:2026-community@sha256:" + otherDigest, wantErr: "compose/docker-compose.neo4j.yml default"},
		{name: "tag-only ref has no digest", tierRef: "ghcr.io/eshu-hq/ci-neo4j-community:latest", gateRef: "ghcr.io/eshu-hq/ci-neo4j-community:latest", composeRef: compose, wantErr: "no full 64-hex sha256 digest"},
		{name: "empty repo with digest", tierRef: "@sha256:" + goodDigest, gateRef: "@sha256:" + goodDigest, composeRef: compose, wantErr: "no full 64-hex sha256 digest"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := validateNeo4jLockstep(tc.tierRef, tc.gateRef, tc.composeRef)
			if tc.wantErr == "" && err != nil {
				t.Fatalf("validateNeo4jLockstep() = %v, want nil", err)
			}
			if tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Fatalf("validateNeo4jLockstep() = %v, want error containing %q", err, tc.wantErr)
			}
		})
	}

	tierDoc := readRepositoryFile(t, "../../../..", "scripts/verify-replay-tier.sh")
	gateDoc := readRepositoryFile(t, "../../../..", ".github/workflows/golden-corpus-gate.yml")
	t.Run("real document parser mutants", func(t *testing.T) {
		t.Parallel()
		liveTier, err := extractNeo4jPin("tier", tierDoc, tierNeo4jImagePattern)
		if err != nil {
			t.Fatalf("extract live tier: %v", err)
		}
		goodGate, err := extractNeo4jPin("gate", gateDoc, gateNeo4jImagePattern)
		if err != nil {
			t.Fatalf("extract gate: %v", err)
		}
		liveMatch := neo4jDigestPattern.FindStringSubmatch(liveTier)
		if liveMatch == nil {
			t.Fatalf("live tier %q has no 64-hex sha256 digest", liveTier)
		}
		liveDigest := liveMatch[1]
		flipped := "a" + liveDigest[1:]
		if liveDigest[0] == 'a' {
			flipped = "b" + liveDigest[1:]
		}
		liveCompose := "neo4j:2026-community@sha256:" + liveDigest
		mutatedTier := strings.Replace(tierDoc, liveDigest, flipped, 1)
		if mutatedTier == tierDoc {
			t.Fatalf("failed to perturb live digest %s in tier script", liveDigest)
		}
		badTier, err := extractNeo4jPin("tier", mutatedTier, tierNeo4jImagePattern)
		if err != nil {
			t.Fatalf("extract perturbed tier: %v", err)
		}
		if err := validateNeo4jLockstep(badTier, goodGate, liveCompose); err == nil || !strings.Contains(err.Error(), "differs from golden-corpus-gate") {
			t.Fatalf("perturbed tier script = %v, want tier/gate mismatch error", err)
		}
		mutatedGate := strings.Replace(gateDoc, liveDigest, flipped, 1)
		if mutatedGate == gateDoc {
			t.Fatalf("failed to perturb live digest %s in gate workflow", liveDigest)
		}
		badGate, err := extractNeo4jPin("gate", mutatedGate, gateNeo4jImagePattern)
		if err != nil {
			t.Fatalf("extract perturbed gate: %v", err)
		}
		if err := validateNeo4jLockstep(liveTier, badGate, liveCompose); err == nil || !strings.Contains(err.Error(), "differs from golden-corpus-gate") {
			t.Fatalf("perturbed gate workflow = %v, want tier/gate mismatch error", err)
		}
		for _, bad := range []struct {
			name, doc string
			pat       *regexp.Regexp
		}{
			{"commented tier pin", strings.Replace(tierDoc, `NEO4J_IMAGE="`, `# NEO4J_IMAGE="`, 1), tierNeo4jImagePattern},
			{"same-line tier override", strings.Replace(tierDoc, liveDigest+`"`, liveDigest+`"; NEO4J_IMAGE="neo4j:latest"`, 1), tierNeo4jImagePattern},
			{"duplicate tier pin", tierDoc + "\nNEO4J_IMAGE=\"" + liveTier + "\"\n", tierNeo4jImagePattern},
			{"commented gate pin", strings.Replace(gateDoc, "  NEO4J_IMAGE:", "  # NEO4J_IMAGE:", 1), gateNeo4jImagePattern},
			{"trailing gate token", strings.Replace(gateDoc, liveDigest, liveDigest+" extra", 1), gateNeo4jImagePattern},
		} {
			if _, err := extractNeo4jPin(bad.name, bad.doc, bad.pat); err == nil {
				t.Fatalf("%s unexpectedly extracted a pin", bad.name)
			}
		}
		for _, raw := range []string{"neo4j:2026-community}", "${NEO4J_IMAGE:-" + liveCompose} {
			if _, err := unwrapComposeNeo4jDefault(raw); err == nil {
				t.Fatalf("unwrapComposeNeo4jDefault(%q) = nil, want error", raw)
			}
		}
	})
}
