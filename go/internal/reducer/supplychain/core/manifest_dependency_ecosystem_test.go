// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"context"
	"errors"
	"io"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evidence"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
)

type manifestDependencyCall struct {
	ecosystems   []string
	packageNames []string
}

type groupedManifestDependencyLoader struct {
	*stubSupplyChainImpactFactLoader
	calls              []manifestDependencyCall
	resultsByEcosystem map[string][]facts.Envelope
	refuseOnEcosystem  string
	errOnEcosystem     string
	errToReturn        error
}

func (l *groupedManifestDependencyLoader) ListActivePackageManifestDependencyFactsWithRefusals(
	_ context.Context, ecosystems []string, packageNames []string,
) ([]facts.Envelope, bool, error) {
	l.calls = append(l.calls, manifestDependencyCall{
		ecosystems:   append([]string(nil), ecosystems...),
		packageNames: append([]string(nil), packageNames...),
	})
	if l.refuseOnEcosystem != "" && slices.Contains(ecosystems, l.refuseOnEcosystem) {
		return nil, true, manifestRefusedStubError{}
	}
	if l.errOnEcosystem != "" && slices.Contains(ecosystems, l.errOnEcosystem) {
		return nil, false, l.errToReturn
	}
	var out []facts.Envelope
	for _, eco := range ecosystems {
		out = append(out, l.resultsByEcosystem[eco]...)
	}
	return out, false, nil
}

func multiEcosystemAffectedEnvelopes() []facts.Envelope {
	return []facts.Envelope{
		mavenOSVAffectedPackage(),
		testutil.VulnerabilityAffectedPackageFact(
			"affected-commons-lang", "CVE-2026-1001",
			"maven://repo.maven.apache.org/maven2/org.apache.commons:commons-lang3",
			"gradle", "org.apache.commons:commons-lang3", "3.12.0", "3.14.0",
		),
		testutil.VulnerabilityAffectedPackageFact(
			"affected-undici", "CVE-2026-1002",
			"npm://registry.npmjs.org/undici", "npm", "undici", "6.23.0", "6.23.1",
		),
		testutil.VulnerabilityAffectedPackageFact(
			"affected-requests", "CVE-2026-1003",
			"pypi://pypi.org/requests", "pypi", "requests", "2.31.0", "2.32.0",
		),
		testutil.VulnerabilityAffectedPackageFact(
			"affected-x-net", "CVE-2026-1004",
			"go://proxy.golang.org/golang.org/x/net", "go", "golang.org/x/net", "0.20.0", "0.23.0",
		),
	}
}

func TestLoadActivePackageManifestDependencyFactsGroupsByEcosystem(t *testing.T) {
	t.Parallel()

	observedAt := time.Date(2026, 6, 1, 9, 0, 0, 0, time.UTC)
	makeFact := func(id, file, name, eco, ver string) facts.Envelope {
		env := testutil.PackageManifestDependencyFactWithMetadata(
			testutil.RepositoryID, "svc", file, name, eco, ver, observedAt, map[string]any{},
		)
		env.FactID = id
		return env
	}
	sharedDup := makeFact("fact-shared-dup", "build.sbt", "com.google.code.gson:gson", "sbt", "2.8.8")
	loader := &groupedManifestDependencyLoader{
		stubSupplyChainImpactFactLoader: &stubSupplyChainImpactFactLoader{},
		resultsByEcosystem: map[string][]facts.Envelope{
			"gomod": {makeFact("fact-go-1", "go.mod", "golang.org/x/net", "gomod", "0.20.0"), sharedDup},
			"maven": {
				makeFact("fact-maven-1", "pom.xml", "com.google.code.gson:gson", "maven", "2.8.8"),
				makeFact("fact-sbt-1", "build.sbt", "org.apache.commons:commons-lang3", "sbt", "3.12.0"),
				sharedDup,
			},
			"npm":  {makeFact("fact-npm-1", "package-lock.json", "undici", "npm", "6.23.0")},
			"pypi": {makeFact("fact-pypi-1", "requirements.txt", "requests", "pypi", "2.31.0")},
		},
	}
	handler := SupplyChainImpactHandler{FactLoader: loader}

	got, refused, err := handler.loadActivePackageManifestDependencyFacts(
		context.Background(), multiEcosystemAffectedEnvelopes(),
	)
	if err != nil || refused {
		t.Fatalf("loadActivePackageManifestDependencyFacts() = (refused=%v, err=%v), want (false, nil)", refused, err)
	}

	wantOrder := []string{"gomod", "maven", "npm", "pypi"}
	if len(loader.calls) != len(wantOrder) {
		t.Fatalf("loader calls = %d (%+v), want %d sequential per-ecosystem calls", len(loader.calls), loader.calls, len(wantOrder))
	}
	mavenCalls := 0
	for i, wantEco := range wantOrder {
		if !reflect.DeepEqual(loader.calls[i].ecosystems, []string{wantEco}) {
			t.Fatalf("call[%d].ecosystems = %v, want [%s]", i, loader.calls[i].ecosystems, wantEco)
		}
		if slices.Contains(loader.calls[i].ecosystems, "maven") {
			mavenCalls++
		}
	}
	if mavenCalls != 1 {
		t.Fatalf("calls requesting maven = %d, want 1", mavenCalls)
	}

	if !slices.Contains(loader.calls[0].packageNames, "golang.org/x/net") {
		t.Fatalf("gomod names = %v, want golang.org/x/net", loader.calls[0].packageNames)
	}
	for _, forbidden := range []string{"undici", "requests", "com.google.code.gson:gson"} {
		if slices.Contains(loader.calls[0].packageNames, forbidden) {
			t.Fatalf("gomod names = %v, leaked %q", loader.calls[0].packageNames, forbidden)
		}
	}

	if !slices.Contains(loader.calls[1].packageNames, "com.google.code.gson:gson") ||
		!slices.Contains(loader.calls[1].packageNames, "org.apache.commons:commons-lang3") {
		t.Fatalf("maven names = %v, want maven and normalized gradle coordinates", loader.calls[1].packageNames)
	}
	for _, forbidden := range []string{"undici", "requests", "golang.org/x/net"} {
		if slices.Contains(loader.calls[1].packageNames, forbidden) {
			t.Fatalf("maven names = %v, leaked %q", loader.calls[1].packageNames, forbidden)
		}
	}

	if !reflect.DeepEqual(loader.calls[2].packageNames, []string{"undici"}) {
		t.Fatalf("npm names = %v, want [undici]", loader.calls[2].packageNames)
	}
	if !reflect.DeepEqual(loader.calls[3].packageNames, []string{"requests"}) {
		t.Fatalf("pypi names = %v, want [requests]", loader.calls[3].packageNames)
	}

	gotIDs := make([]string, 0, len(got))
	for _, env := range got {
		gotIDs = append(gotIDs, env.FactID)
	}
	wantIDs := []string{"fact-go-1", "fact-shared-dup", "fact-maven-1", "fact-sbt-1", "fact-npm-1", "fact-pypi-1"}
	if !reflect.DeepEqual(gotIDs, wantIDs) {
		t.Fatalf("returned FactIDs = %v, want %v", gotIDs, wantIDs)
	}
}

func TestLoadScopedPackageManifestDependencyFactsPreservesPerEcosystemSeeds(t *testing.T) {
	t.Parallel()

	stamp := []string{"CVE-2026-2001", "CVE-2026-2002"}
	filterEnvelopes := []facts.Envelope{
		testutil.VulnerabilityAffectedPackageFact(
			"affected-urllib3", "CVE-2026-2001",
			"pypi://pypi.org/urllib3", "pypi", "urllib3", "2.0.0", "2.2.0",
		),
	}
	seeds := []ScopedFindingPackage{
		{
			CVEID: "CVE-2026-2001", PackageID: "npm://registry.npmjs.org/lodash",
			PURL: "pkg:npm/lodash@4.17.20", PackageName: "lodash", Ecosystem: "npm",
		},
		{
			CVEID: "CVE-2026-2002", PackageID: "maven://repo.maven.apache.org/maven2/com.google.guava:guava",
			PURL: "pkg:maven/com.google.guava/guava@31.1-jre", PackageName: "guava", Ecosystem: "maven",
		},
		{
			CVEID: "CVE-2026-2002", PackageID: "go://proxy.golang.org/github.com/gin-gonic/gin",
			PackageName: "github.com/gin-gonic/gin", Ecosystem: "go",
		},
	}
	scoped, ok := evidence.SeedScopedSupplyChainImpactScope(filterEnvelopes, seeds, stamp)
	if !ok {
		t.Fatal("seedScopedSupplyChainImpactScope() = false, want true")
	}

	loader := &groupedManifestDependencyLoader{
		stubSupplyChainImpactFactLoader: &stubSupplyChainImpactFactLoader{},
		resultsByEcosystem:              map[string][]facts.Envelope{},
	}
	handler := SupplyChainImpactHandler{FactLoader: loader}

	if _, refused, err := handler.loadScopedPackageManifestDependencyFacts(
		context.Background(), filterEnvelopes, filterEnvelopes, scoped,
	); err != nil || refused {
		t.Fatalf("loadScopedPackageManifestDependencyFacts() = (refused=%v, err=%v), want (false, nil)", refused, err)
	}

	wantOrder := []string{"gomod", "maven", "npm", "pypi"}
	if len(loader.calls) != len(wantOrder) {
		t.Fatalf("loader calls = %d (%+v), want %d", len(loader.calls), loader.calls, len(wantOrder))
	}
	for i, wantEco := range wantOrder {
		if !reflect.DeepEqual(loader.calls[i].ecosystems, []string{wantEco}) {
			t.Fatalf("call[%d].ecosystems = %v, want [%s]", i, loader.calls[i].ecosystems, wantEco)
		}
	}
	if !slices.Contains(loader.calls[0].packageNames, "github.com/gin-gonic/gin") ||
		slices.Contains(loader.calls[0].packageNames, "lodash") ||
		slices.Contains(loader.calls[0].packageNames, "urllib3") {
		t.Fatalf("gomod scoped names = %v, want only gomod seed names", loader.calls[0].packageNames)
	}
	if !slices.Contains(loader.calls[1].packageNames, "com.google.guava:guava") ||
		slices.Contains(loader.calls[1].packageNames, "lodash") ||
		slices.Contains(loader.calls[1].packageNames, "urllib3") {
		t.Fatalf("maven scoped names = %v, want only maven seed names", loader.calls[1].packageNames)
	}
	if !reflect.DeepEqual(loader.calls[2].packageNames, []string{"lodash"}) {
		t.Fatalf("npm scoped names = %v, want [lodash]", loader.calls[2].packageNames)
	}
	if !reflect.DeepEqual(loader.calls[3].packageNames, []string{"urllib3"}) {
		t.Fatalf("pypi scoped names = %v, want [urllib3]", loader.calls[3].packageNames)
	}

	t.Run("advisory seed names survive nil filter envelopes", func(t *testing.T) {
		t.Parallel()
		advisoryEnvelopes := []facts.Envelope{
			mavenOSVAffectedPackage(),
			testutil.VulnerabilityAffectedPackageFact(
				"affected-undici-seed", "CVE-2026-2004",
				"npm://registry.npmjs.org/undici", "npm", "undici", "6.23.0", "6.23.1",
			),
		}
		advisoryScoped, ok := evidence.SeedScopedSupplyChainImpactScope(
			advisoryEnvelopes, nil, []string{"CVE-2022-25647", "CVE-2026-2004"},
		)
		if !ok {
			t.Fatal("seedScopedSupplyChainImpactScope() = false, want true")
		}
		advisoryLoader := &groupedManifestDependencyLoader{
			stubSupplyChainImpactFactLoader: &stubSupplyChainImpactFactLoader{},
			resultsByEcosystem:              map[string][]facts.Envelope{},
		}
		advisoryHandler := SupplyChainImpactHandler{FactLoader: advisoryLoader}
		if _, refused, err := advisoryHandler.loadScopedPackageManifestDependencyFacts(
			context.Background(), advisoryEnvelopes, nil, advisoryScoped,
		); err != nil || refused {
			t.Fatalf("loadScopedPackageManifestDependencyFacts() = (refused=%v, err=%v), want (false, nil)", refused, err)
		}
		if len(advisoryLoader.calls) != 2 {
			t.Fatalf("loader calls = %d (%+v), want 2 (maven, npm)", len(advisoryLoader.calls), advisoryLoader.calls)
		}
		if !reflect.DeepEqual(advisoryLoader.calls[0].ecosystems, []string{"maven"}) ||
			!slices.Contains(advisoryLoader.calls[0].packageNames, "com.google.code.gson:gson") ||
			slices.Contains(advisoryLoader.calls[0].packageNames, "undici") {
			t.Fatalf("maven call = %+v, want maven seed names without undici", advisoryLoader.calls[0])
		}
		if !reflect.DeepEqual(advisoryLoader.calls[1].ecosystems, []string{"npm"}) ||
			!reflect.DeepEqual(advisoryLoader.calls[1].packageNames, []string{"undici"}) {
			t.Fatalf("npm call = %+v, want [undici]", advisoryLoader.calls[1])
		}
	})
}

func TestLoadScopedPackageManifestDependencyFactsFoldsEmptyEcosystemSeedFallback(t *testing.T) {
	t.Parallel()

	seeds := []ScopedFindingPackage{
		{CVEID: "CVE-2026-2003", PackageID: "npm://registry.npmjs.org/undici", PackageName: "undici", Ecosystem: "npm"},
		{CVEID: "CVE-2026-2003", PackageID: "pypi://pypi.org/requests", PackageName: "requests", Ecosystem: "pypi"},
		{CVEID: "CVE-2026-2003", PackageID: "generic://unknown/legacy-pkg", PackageName: "legacy-pkg", Ecosystem: ""},
	}
	scoped, ok := evidence.SeedScopedSupplyChainImpactScope(nil, seeds, []string{"CVE-2026-2003"})
	if !ok {
		t.Fatal("seedScopedSupplyChainImpactScope() = false, want true")
	}

	loader := &groupedManifestDependencyLoader{
		stubSupplyChainImpactFactLoader: &stubSupplyChainImpactFactLoader{},
		resultsByEcosystem:              map[string][]facts.Envelope{},
	}
	handler := SupplyChainImpactHandler{FactLoader: loader}

	if _, refused, err := handler.loadScopedPackageManifestDependencyFacts(
		context.Background(), nil, nil, scoped,
	); err != nil || refused {
		t.Fatalf("loadScopedPackageManifestDependencyFacts() = (refused=%v, err=%v), want (false, nil)", refused, err)
	}

	if len(loader.calls) != 2 {
		t.Fatalf("loader calls = %d (%+v), want 2 (npm, pypi)", len(loader.calls), loader.calls)
	}
	if !reflect.DeepEqual(loader.calls[0].ecosystems, []string{"npm"}) ||
		!slices.Contains(loader.calls[0].packageNames, "undici") ||
		!slices.Contains(loader.calls[0].packageNames, "legacy-pkg") ||
		slices.Contains(loader.calls[0].packageNames, "requests") {
		t.Fatalf("npm call = %+v, want undici + legacy-pkg without requests", loader.calls[0])
	}
	if !reflect.DeepEqual(loader.calls[1].ecosystems, []string{"pypi"}) ||
		!slices.Contains(loader.calls[1].packageNames, "requests") ||
		!slices.Contains(loader.calls[1].packageNames, "legacy-pkg") ||
		slices.Contains(loader.calls[1].packageNames, "undici") {
		t.Fatalf("pypi call = %+v, want requests + legacy-pkg without undici", loader.calls[1])
	}
}

func TestLoadManifestDependencyFactsRefusalShortCircuits(t *testing.T) {
	t.Parallel()

	envelopes := multiEcosystemAffectedEnvelopes()
	scoped, ok := evidence.SeedScopedSupplyChainImpactScope(envelopes, nil, []string{
		"CVE-2022-25647", "CVE-2026-1001", "CVE-2026-1002", "CVE-2026-1003", "CVE-2026-1004",
	})
	if !ok {
		t.Fatal("seedScopedSupplyChainImpactScope() = false, want true")
	}

	cases := []struct {
		name              string
		scoped            *evidence.ScopedSupplyChainImpactScope
		refuseOnEcosystem string
		wantCalls         int
	}{
		{name: "active first bucket", scoped: nil, refuseOnEcosystem: "gomod", wantCalls: 1},
		{name: "active second bucket", scoped: nil, refuseOnEcosystem: "maven", wantCalls: 2},
		{name: "scoped first bucket", scoped: scoped, refuseOnEcosystem: "gomod", wantCalls: 1},
		{name: "scoped second bucket", scoped: scoped, refuseOnEcosystem: "maven", wantCalls: 2},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			loader := &groupedManifestDependencyLoader{
				stubSupplyChainImpactFactLoader: &stubSupplyChainImpactFactLoader{},
				resultsByEcosystem:              map[string][]facts.Envelope{"gomod": {{FactID: "fact-go-partial"}}},
				refuseOnEcosystem:               tc.refuseOnEcosystem,
			}
			handler := SupplyChainImpactHandler{FactLoader: loader}

			deps, refused, err := handler.loadScopedPackageManifestDependencyFacts(
				context.Background(), envelopes, envelopes, tc.scoped,
			)
			if err != nil || !refused || deps != nil {
				t.Fatalf("got (deps=%v, refused=%v, err=%v), want (nil, true, nil)", deps, refused, err)
			}
			if len(loader.calls) != tc.wantCalls {
				t.Fatalf("loader calls = %d (%+v), want %d (must stop on refusal)", len(loader.calls), loader.calls, tc.wantCalls)
			}
		})
	}
}

func TestLoadManifestDependencyFactsErrorShortCircuitsAndClassifies(t *testing.T) {
	t.Parallel()

	envelopes := multiEcosystemAffectedEnvelopes()
	scoped, ok := evidence.SeedScopedSupplyChainImpactScope(envelopes, nil, []string{
		"CVE-2022-25647", "CVE-2026-1001", "CVE-2026-1002", "CVE-2026-1003", "CVE-2026-1004",
	})
	if !ok {
		t.Fatal("seedScopedSupplyChainImpactScope() = false, want true")
	}

	plainErr := errors.New("boom")
	cases := []struct {
		name           string
		scoped         *evidence.ScopedSupplyChainImpactScope
		errOnEcosystem string
		errToReturn    error
		wantCalls      int
		wantRetryable  bool
	}{
		{name: "active retryable second bucket", scoped: nil, errOnEcosystem: "maven", errToReturn: io.ErrUnexpectedEOF, wantCalls: 2, wantRetryable: true},
		{name: "scoped retryable second bucket", scoped: scoped, errOnEcosystem: "maven", errToReturn: io.ErrUnexpectedEOF, wantCalls: 2, wantRetryable: true},
		{name: "active non-retryable first bucket", scoped: nil, errOnEcosystem: "gomod", errToReturn: plainErr, wantCalls: 1, wantRetryable: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			loader := &groupedManifestDependencyLoader{
				stubSupplyChainImpactFactLoader: &stubSupplyChainImpactFactLoader{},
				resultsByEcosystem:              map[string][]facts.Envelope{"gomod": {{FactID: "fact-go-partial"}}},
				errOnEcosystem:                  tc.errOnEcosystem,
				errToReturn:                     tc.errToReturn,
			}
			handler := SupplyChainImpactHandler{FactLoader: loader}

			deps, refused, err := handler.loadScopedPackageManifestDependencyFacts(
				context.Background(), envelopes, envelopes, tc.scoped,
			)
			if refused || deps != nil {
				t.Fatalf("got (deps=%v, refused=%v), want (nil, false)", deps, refused)
			}
			if !errors.Is(err, tc.errToReturn) {
				t.Fatalf("err = %v, want %v", err, tc.errToReturn)
			}
			if got := reducercontract.IsRetryable(err); got != tc.wantRetryable {
				t.Fatalf("IsRetryable(err) = %v, want %v", got, tc.wantRetryable)
			}
			if len(loader.calls) != tc.wantCalls {
				t.Fatalf("loader calls = %d (%+v), want %d (must stop on error)", len(loader.calls), loader.calls, tc.wantCalls)
			}
		})
	}
}

func TestLoadManifestDependencyFactsSingleEcosystemSingleCall(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		testutil.VulnerabilityAffectedPackageFact(
			"affected-undici", "CVE-2026-3001",
			"npm://registry.npmjs.org/undici", "npm", "undici", "6.23.0", "6.23.1",
		),
		testutil.VulnerabilityAffectedPackageFact(
			"affected-lodash", "CVE-2026-3001",
			"npm://registry.npmjs.org/lodash", "nodejs", "lodash", "4.17.20", "4.17.21",
		),
	}
	scoped, ok := evidence.SeedScopedSupplyChainImpactScope(envelopes, []ScopedFindingPackage{{
		CVEID: "CVE-2026-3001", PackageID: "npm://registry.npmjs.org/express",
		PackageName: "express", Ecosystem: "npm",
	}}, []string{"CVE-2026-3001"})
	if !ok {
		t.Fatal("seedScopedSupplyChainImpactScope() = false, want true")
	}

	for _, tc := range []struct {
		name      string
		scoped    *evidence.ScopedSupplyChainImpactScope
		wantNames []string
	}{
		{name: "active", scoped: nil, wantNames: []string{"lodash", "undici"}},
		{name: "scoped", scoped: scoped, wantNames: []string{"express", "lodash", "undici"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			loader := &groupedManifestDependencyLoader{
				stubSupplyChainImpactFactLoader: &stubSupplyChainImpactFactLoader{},
				resultsByEcosystem:              map[string][]facts.Envelope{"npm": {{FactID: "fact-npm-only"}}},
			}
			handler := SupplyChainImpactHandler{FactLoader: loader}
			deps, refused, err := handler.loadScopedPackageManifestDependencyFacts(
				context.Background(), envelopes, envelopes, tc.scoped,
			)
			if err != nil || refused {
				t.Fatalf("got (refused=%v, err=%v), want (false, nil)", refused, err)
			}
			if len(loader.calls) != 1 {
				t.Fatalf("loader calls = %d (%+v), want exactly 1", len(loader.calls), loader.calls)
			}
			if !reflect.DeepEqual(loader.calls[0].ecosystems, []string{"npm"}) {
				t.Fatalf("ecosystems = %v, want [npm]", loader.calls[0].ecosystems)
			}
			if !reflect.DeepEqual(loader.calls[0].packageNames, tc.wantNames) {
				t.Fatalf("packageNames = %v, want %v", loader.calls[0].packageNames, tc.wantNames)
			}
			if len(deps) != 1 || deps[0].FactID != "fact-npm-only" {
				t.Fatalf("deps = %+v, want [fact-npm-only]", deps)
			}
		})
	}
}
