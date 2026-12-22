// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runtime

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

const nornicDBPinnedImage = "ghcr.io/eshu-hq/nornicdb-amd64-cpu:v1.5.2-hotfix@sha256:ece888de07a150a353f8fbf4755bb92f1126b3878828b81b964fcefaec956ac5"

func TestNornicDBComposeDefaultPinsPublishedImage(t *testing.T) {
	t.Parallel()

	doc := readComposeDocument(t, "docker-compose.yaml")
	service := requireComposeService(t, doc, "nornicdb")
	if want := "${NORNICDB_IMAGE:-" + nornicDBPinnedImage + "}"; service.Image != want {
		t.Fatalf("nornicdb image = %q, want immutable pinned default %q", service.Image, want)
	}
	content := readRepositoryFile(t, deployCheckoutRoot(t), "compose/docker-compose.yaml")
	if want := "pull_policy: ${NORNICDB_PULL_POLICY:-missing}"; !strings.Contains(content, want) {
		t.Fatalf("nornicdb service missing cache-safe immutable pull policy %q", want)
	}
	var raw struct {
		Services map[string]map[string]any `yaml:"services"`
	}
	if err := yaml.Unmarshal([]byte(content), &raw); err != nil {
		t.Fatalf("parse docker-compose.yaml for raw service keys: %v", err)
	}
	if build, ok := raw.Services["nornicdb"]["build"]; ok {
		t.Fatalf("nornicdb default unexpectedly carries a source build: %#v", build)
	}
}

func TestNornicDBComposeDocumentsImageAndPullPolicyOverrides(t *testing.T) {
	t.Parallel()

	docs := readRepositoryFile(t, deployCheckoutRoot(t), "docs/run-locally/docker-compose.md")
	docs = strings.Join(strings.Fields(docs), " ")
	for _, want := range []string{
		"NORNICDB_IMAGE",
		"NORNICDB_PULL_POLICY",
		"pull policy `missing`",
		"v1.5.2-hotfix@sha256:ece888de07a150a353f8fbf4755bb92f1126b3878828b81b964fcefaec956ac5",
		"fresh graph volume",
		"Never start an older NornicDB binary on a volume modified by v1.3.3",
		"reports `NornicDB v1.5.2-hotfix`",
	} {
		if !strings.Contains(docs, want) {
			t.Fatalf("docker compose docs missing exact-source override guidance %q", want)
		}
	}
}

func TestNornicDBRuntimeReadmeTracksPinnedDefault(t *testing.T) {
	t.Parallel()

	docs := readRepositoryFile(t, "../../..", "go/internal/runtime/README.md")
	want := "Compose pulls the immutable eshu-hq self-built NornicDB image by default"
	if !strings.Contains(strings.Join(strings.Fields(docs), " "), want) {
		t.Fatalf("runtime README missing current NornicDB published-image contract %q", want)
	}
}

func TestNornicDBComposeDefaultsToLiveProvenAmd64Platform(t *testing.T) {
	t.Parallel()

	doc := readComposeDocument(t, "docker-compose.yaml")
	service := requireComposeService(t, doc, "nornicdb")
	want := "${NORNICDB_PLATFORM:-linux/amd64}"
	if service.Platform != want {
		t.Fatalf("nornicdb platform = %q, want live-proven default %q", service.Platform, want)
	}
}

func TestNornicDBComposeDefaultsToFreshV132FormatGraphVolume(t *testing.T) {
	t.Parallel()

	doc := readComposeDocument(t, "docker-compose.yaml")
	service := requireComposeService(t, doc, "nornicdb")
	assertComposeNamedVolume(t, service, "nornicdb_v132_data", "/data")
	if _, ok := doc.Volumes["nornicdb_v132_data"]; !ok {
		t.Fatal("docker-compose.yaml does not declare the v1.3.2-format graph volume reused by v1.3.3")
	}
	if _, ok := doc.Volumes["nornicdb_data"]; ok {
		t.Fatal("docker-compose.yaml still declares the pre-v1.3.2 graph volume")
	}
}

func TestNornicDBDefaultNoLongerCarriesSourceBuildControls(t *testing.T) {
	t.Parallel()

	for _, file := range []struct {
		root, rel string
	}{
		{deployCheckoutRoot(t), "compose/docker-compose.yaml"},
		{deployCheckoutRoot(t), "docs/run-locally/docker-compose.md"},
		{"../../..", ".github/workflows/ifa-determinism-gate.yml"},
		{"../../..", ".github/workflows/e2e-tests.yml"},
		{"../../..", ".github/workflows/golden-corpus-gate.yml"},
		{"../../..", ".github/workflows/frontend.yml"},
	} {
		content := readRepositoryFile(t, file.root, file.rel)
		if strings.Contains(content, "NORNICDB_HEADLESS") {
			t.Fatalf("%s still carries NORNICDB_HEADLESS after the default moved from a source build to a published image", file.rel)
		}
	}
}

func TestNornicDBComposeDisablesSearchIndexPersistence(t *testing.T) {
	t.Parallel()

	content := readRepositoryFile(t, deployCheckoutRoot(t), "compose/docker-compose.yaml")
	want := `NORNICDB_PERSIST_SEARCH_INDEXES: "false"`
	if !strings.Contains(content, want) {
		t.Fatalf("docker-compose.yaml must not persist disabled NornicDB search indexes for graph-only startup, want %q", want)
	}
}

func TestNornicDBComposeDisablesEmbeddingsByDefault(t *testing.T) {
	t.Parallel()

	content := readRepositoryFile(t, deployCheckoutRoot(t), "compose/docker-compose.yaml")
	want := `NORNICDB_EMBEDDING_ENABLED: "false"`
	if !strings.Contains(content, want) {
		t.Fatalf("docker-compose.yaml must disable NornicDB embeddings for indexing by default, want %q", want)
	}
}

func TestNornicDBComposeDisablesSearchIndexesByDefault(t *testing.T) {
	t.Parallel()

	doc := readComposeDocument(t, "docker-compose.yaml")
	service := requireComposeService(t, doc, "nornicdb")

	for key, want := range map[string]string{
		"NORNICDB_SEARCH_BM25_ENABLED":   "false",
		"NORNICDB_SEARCH_VECTOR_ENABLED": "false",
		"NORNICDB_SEARCH_BM25_WARMING":   "lazy",
		"NORNICDB_SEARCH_VECTOR_WARMING": "lazy",
		"NORNICDB_ASYNC_WRITES_ENABLED":  "false",
		"NORNICDB_HEIMDALL_ENABLED":      "false",
		"NORNICDB_QDRANT_GRPC_ENABLED":   "false",
		"NORNICDB_EMBEDDING_ENABLED":     "false",
	} {
		assertComposeEnv(t, service, key, want)
	}
}

func TestNornicDBGraphOnlySearchStartupDocsTrackSupportedKnobs(t *testing.T) {
	t.Parallel()

	docs := readRepositoryFile(t, deployCheckoutRoot(t), "docs/run-locally/docker-compose.md")
	for _, want := range []string{
		"NORNICDB_EMBEDDING_ENABLED=false",
		"NORNICDB_PERSIST_SEARCH_INDEXES=false",
		"NORNICDB_SEARCH_BM25_ENABLED=false",
		"NORNICDB_SEARCH_VECTOR_ENABLED=false",
		"NORNICDB_SEARCH_BM25_WARMING=lazy",
		"NORNICDB_SEARCH_VECTOR_WARMING=lazy",
	} {
		if !strings.Contains(docs, want) {
			t.Fatalf("docker compose docs missing NornicDB search startup note %q", want)
		}
	}

	compose := readRepositoryFile(t, deployCheckoutRoot(t), "compose/docker-compose.yaml")
	if strings.Contains(compose, "NORNICDB_SEARCH_ENABLED") {
		t.Fatal("docker-compose.yaml must not advertise unsupported NORNICDB_SEARCH_ENABLED")
	}
}

func TestNornicDBEnvironmentDocsTrackGraphOnlySearchControls(t *testing.T) {
	t.Parallel()

	docs := readRepositoryFile(t, "../../..", "docs/public/reference/environment-ingestion-queues.md")
	for _, want := range []string{
		"| `NORNICDB_PERSIST_SEARCH_INDEXES` | `false` in Eshu Compose and Helm |",
		"| `NORNICDB_SEARCH_BM25_ENABLED` | `false` in Eshu Compose and Helm |",
		"| `NORNICDB_SEARCH_VECTOR_ENABLED` | `false` in Eshu Compose and Helm |",
		"| `NORNICDB_SEARCH_BM25_WARMING` | `lazy` in Eshu Compose and Helm |",
		"| `NORNICDB_SEARCH_VECTOR_WARMING` | `lazy` in Eshu Compose and Helm |",
	} {
		if !strings.Contains(docs, want) {
			t.Fatalf("environment docs missing graph-only NornicDB control row %q", want)
		}
	}

	for _, stale := range []string{
		"| `NORNICDB_PERSIST_SEARCH_INDEXES` | `true` in Eshu Compose and Helm |",
		"Do not treat unpinned NornicDB BM25/vector disable or lazy-warming variables as",
		"uses persistence plus disabled embeddings as mitigation",
	} {
		if strings.Contains(docs, stale) {
			t.Fatalf("environment docs still carry stale NornicDB search startup guidance %q", stale)
		}
	}
}

func TestNornicDBGraphSearchSplitDesignTracksImplementedStabilization(t *testing.T) {
	t.Parallel()

	docs := readRepositoryFile(t, "../../..", "docs/internal/design/430-nornicdb-graph-search-split.md")
	if strings.Contains(docs, "Design only; no code, schema,") {
		t.Fatal("issue-430 design doc still says the graph-only startup stabilization has no code or config changes")
	}
	normalizedDocs := strings.Join(strings.Fields(docs), " ")
	for _, want := range []string{
		"Phase-1 stabilization status:",
		"Compose and Helm pin the same eshu-hq self-built NornicDB image by digest; the R-5 replay gate runs Neo4j since #10223",
		"Runtime contract tests enforce the graph-only NornicDB controls",
	} {
		if !strings.Contains(normalizedDocs, want) {
			t.Fatalf("issue-430 design doc missing implemented stabilization status %q", want)
		}
	}
}

// digestedImageRef requires a full 64-hex sha256 digest. A tag-only reference
// must not satisfy the lockstep assertion: Docker Hub can retarget a tag
// without any repository change, which is the whole reason these pins exist.
var digestedImageRef = regexp.MustCompile(`^[^:@\s]+:[^@\s]+@sha256:[0-9a-f]{64}$`)

// TestHelmNornicDBImageMatchesComposeDefault binds the chart's bundled NornicDB
// default to the Compose default and the validated pinned artifact.
//
// Before #6296 the chart's image had no gate coverage at all: B-7 and the e2e
// workflows then drove a Compose-only source build rather than the chart's
// published image. Putting the chart and Compose default on one artifact bought
// that coverage, and this test keeps the current pinned digest in lockstep.
// TestNornicDBGraphSearchSplitDesignTracksImplementedStabilization pins the
// design doc's prose.
//
// Since #10223 the R-5 replay gate runs Neo4j, so it no longer exercises this
// image: the replay-tier legs retired with the retarget, and this test now
// holds only chart, Compose default, pin, governance proof, and operator docs
// in static lockstep. Zero CI execution coverage for NornicDB remains, per the
// owner's NornicDB-off decision.
//
// The reference is compared whole (repository, tag, and digest), not digest
// alone: a chart that pointed a different repository at the same digest would
// silently stop matching the pinned artifact this test holds.
func TestHelmNornicDBImageMatchesComposeDefault(t *testing.T) {
	t.Parallel()

	valuesYAML := readRepositoryFile(t, deployCheckoutRoot(t), "helm/eshu/values.yaml")
	var values map[string]any
	if err := yaml.Unmarshal([]byte(valuesYAML), &values); err != nil {
		t.Fatalf("parse helm/eshu/values.yaml: %v", err)
	}
	image := helmMap(helmMap(values["nornicdb"])["image"])
	repository, _ := image["repository"].(string)
	tag, _ := image["tag"].(string)
	if repository == "" || tag == "" {
		t.Fatalf("nornicdb.image.repository/tag missing from helm/eshu/values.yaml, got repository=%q tag=%q", repository, tag)
	}
	chartRef := repository + ":" + tag
	if !digestedImageRef.MatchString(chartRef) {
		t.Fatalf("chart nornicdb image %q is not pinned by a full sha256 digest; a tag alone can be retargeted upstream without a repository change", chartRef)
	}
	if chartRef != nornicDBPinnedImage {
		t.Fatalf("chart NornicDB image = %q, want validated pinned artifact %q", chartRef, nornicDBPinnedImage)
	}

	compose := readComposeDocument(t, "docker-compose.yaml")
	composeRef := strings.TrimSuffix(strings.TrimPrefix(requireComposeService(t, compose, "nornicdb").Image, "${NORNICDB_IMAGE:-"), "}")
	if composeRef != chartRef {
		t.Fatalf("docker-compose.yaml defaults to %q but helm/eshu/values.yaml renders %q", composeRef, chartRef)
	}

	operatorDocs := readRepositoryFile(t, deployCheckoutRoot(t), "docs/kubernetes/helm-routing-and-storage-values.md")
	if !strings.Contains(operatorDocs, tag) {
		t.Fatalf("docs/kubernetes/helm-routing-and-storage-values.md does not name the chart's nornicdb.image.tag %q, so operators read a stale pin", tag)
	}

	// The k8s two-team governance proof script moved to eshu-deploy with the
	// chart; its lockstep-image assertion travels in the dest-repo change
	// proposal, not here: the pinned checkout predates the proof's arrival.

	governanceYAML := readRepositoryFile(t, deployCheckoutRoot(t), "helm/eshu/ci/governance-two-team-k8s.values.yaml")
	var governanceValues map[string]any
	if err := yaml.Unmarshal([]byte(governanceYAML), &governanceValues); err != nil {
		t.Fatalf("parse governance-two-team-k8s.values.yaml: %v", err)
	}
	governanceImage := helmMap(helmMap(governanceValues["nornicdb"])["image"])
	governanceRef, _ := governanceImage["repository"].(string)
	governanceTag, _ := governanceImage["tag"].(string)
	if governanceRef+":"+governanceTag != chartRef {
		t.Fatalf("governance proof renders %q, want lockstep image %q", governanceRef+":"+governanceTag, chartRef)
	}
}

// The patterns below extract the Neo4j pins from their three declaration
// sites. neo4jDigestPattern accepts both "repo@sha256:..." and
// "repo:tag@sha256:..." because the CI mirror ref is tag-less while the
// Compose default carries the Docker Hub tag; digestedImageRef above would
// reject the tag-less form.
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

	tierScript := readRepositoryFile(t, "../../..", "scripts/verify-replay-tier.sh")
	tierRef, err := extractNeo4jPin("scripts/verify-replay-tier.sh", tierScript, tierNeo4jImagePattern)
	if err != nil {
		t.Fatal(err)
	}

	gateWorkflow := readRepositoryFile(t, "../../..", ".github/workflows/golden-corpus-gate.yml")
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

	tierDoc := readRepositoryFile(t, "../../..", "scripts/verify-replay-tier.sh")
	gateDoc := readRepositoryFile(t, "../../..", ".github/workflows/golden-corpus-gate.yml")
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
