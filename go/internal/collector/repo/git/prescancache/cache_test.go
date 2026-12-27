// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package prescancache

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/parser"
)

const (
	testScopeID        = "git:repo:demo"
	testParserVersion  = "parser-v1"
	testConfigDigest   = "cfg-digest-v1"
	testConfigDigestV2 = "cfg-digest-v2"
)

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestPrescanCacheIncrementalImportsAndGoPass5Parity(t *testing.T) {
	t.Parallel()

	repoRoot := t.TempDir()
	cacheDir := t.TempDir()

	writeTestFile(t, filepath.Join(repoRoot, "go.mod"), "module example.com/demo\n\ngo 1.24\n")
	writeTestFile(t, filepath.Join(repoRoot, "pkg", "dep", "dep.go"), `package dep

type Client struct{}
func (Client) Ping() {}
func (Client) Pong() {}
`)
	writeTestFile(t, filepath.Join(repoRoot, "pkg", "svc", "iface.go"), `package svc

import "example.com/demo/pkg/dep"

type Provider interface {
	Client() *dep.Client
}
`)
	writeTestFile(t, filepath.Join(repoRoot, "pkg", "svc", "caller1.go"), `package svc

func Use1(p Provider) {
	p.Client().Ping()
}
`)
	writeTestFile(t, filepath.Join(repoRoot, "pkg", "svc", "caller2.go"), `package svc

func Use2(p Provider) {
	p.Client().Pong()
}
`)
	writeTestFile(t, filepath.Join(repoRoot, "pkg", "other", "other.go"), `package other

func Helper() {}
`)
	writeTestFile(t, filepath.Join(repoRoot, "app.py"), "class App:\n    pass\n")
	writeTestFile(t, filepath.Join(repoRoot, "util.py"), "class Util:\n    pass\n")

	allPaths := []string{
		filepath.Join(repoRoot, "app.py"),
		filepath.Join(repoRoot, "pkg", "dep", "dep.go"),
		filepath.Join(repoRoot, "pkg", "other", "other.go"),
		filepath.Join(repoRoot, "pkg", "svc", "caller1.go"),
		filepath.Join(repoRoot, "pkg", "svc", "caller2.go"),
		filepath.Join(repoRoot, "pkg", "svc", "iface.go"),
		filepath.Join(repoRoot, "util.py"),
	}

	engine, err := parser.DefaultEngine()
	if err != nil {
		t.Fatalf("DefaultEngine() error = %v", err)
	}

	goModDigest, err := ComputeGoModDigest(repoRoot, allPaths)
	if err != nil {
		t.Fatalf("ComputeGoModDigest() error = %v", err)
	}

	// 1. Full snapshot populates cache.
	cache := NewEmpty(testScopeID, repoRoot, goModDigest, testParserVersion, testConfigDigest)
	fullImp, err := RunImportPreScan(engine, cache, false, false, false, allPaths, allPaths, nil, nil, 2)
	if err != nil {
		t.Fatalf("full RunImportPreScan() error = %v", err)
	}
	fullGo, err := RunGoSemanticPreScan(engine, cache, false, false, false, allPaths, nil, nil, 2)
	if err != nil {
		t.Fatalf("full RunGoSemanticPreScan() error = %v", err)
	}
	if err := Save(cacheDir, cache); err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	if fullImp.ScannedCount != len(allPaths) || fullGo.Pass1ScannedCount != 5 {
		t.Fatalf("full counts = imp:%d pass1:%d, want %d and 5", fullImp.ScannedCount, fullGo.Pass1ScannedCount, len(allPaths))
	}

	// 2. Edit 1 Go file without changing package InterfaceReturnsDigest:
	// Pass 1 scans 1 file, Pass 5 scans ONLY 1 file (caller1.go)!
	writeTestFile(t, filepath.Join(repoRoot, "pkg", "svc", "caller1.go"), `package svc

func Use1Updated(p Provider) {
	p.Client().Ping()
}
`)
	loaded, ok := Load(cacheDir, testScopeID, repoRoot, goModDigest, testParserVersion, testConfigDigest)
	if !ok {
		t.Fatal("Load() = false, want cache hit")
	}
	deltaImp, err := RunImportPreScan(engine, loaded, true, true, false, allPaths, allPaths, []string{"pkg/svc/caller1.go"}, nil, 2)
	if err != nil {
		t.Fatalf("delta RunImportPreScan() error = %v", err)
	}
	deltaGo, err := RunGoSemanticPreScan(engine, loaded, true, true, false, allPaths, []string{"pkg/svc/caller1.go"}, nil, 2)
	if err != nil {
		t.Fatalf("delta RunGoSemanticPreScan() error = %v", err)
	}
	if deltaImp.ScannedCount != 1 {
		t.Fatalf("delta import ScannedCount = %d, want 1", deltaImp.ScannedCount)
	}
	if deltaGo.Pass1ScannedCount != 1 || deltaGo.Pass5ScannedCount != 1 {
		t.Fatalf("delta Go counts = pass1:%d pass5:%d, want 1 and 1", deltaGo.Pass1ScannedCount, deltaGo.Pass5ScannedCount)
	}

	// Parity check against uncached full pre-scan!
	wantImp, _, _, err := engine.PreScanRepositoryPathsSkippingOversizeStats(repoRoot, allPaths, 2)
	if err != nil {
		t.Fatalf("uncached import prescan error = %v", err)
	}
	wantGo, err := engine.PreScanGoPackageSemanticRootsWithWorkers(repoRoot, allPaths, 2)
	if err != nil {
		t.Fatalf("uncached go prescan error = %v", err)
	}
	if !reflect.DeepEqual(deltaImp.ImportsMap, wantImp) {
		t.Fatalf("cached delta ImportsMap != uncached:\ngot:  %#v\nwant: %#v", deltaImp.ImportsMap, wantImp)
	}
	if !reflect.DeepEqual(deltaGo.Roots, wantGo) {
		t.Fatalf("cached delta GoPackageSemanticRoots != uncached:\ngot:  %#v\nwant: %#v", deltaGo.Roots, wantGo)
	}
	if err := Save(cacheDir, loaded); err != nil {
		t.Fatalf("Save() after delta 1 error = %v", err)
	}

	// 3. Edit iface.go changing InterfaceReturnsDigest for pkg/svc:
	// Pass 1 scans 1 file (iface.go), Pass 5 scans all 3 files in pkg/svc (NOT pkg/dep or pkg/other)!
	writeTestFile(t, filepath.Join(repoRoot, "pkg", "svc", "iface.go"), `package svc

import "example.com/demo/pkg/dep"

type Provider interface {
	Client() *dep.Client
	AltClient() *dep.Client
}
`)
	loaded2, ok := Load(cacheDir, testScopeID, repoRoot, goModDigest, testParserVersion, testConfigDigest)
	if !ok {
		t.Fatal("Load() #2 = false, want cache hit")
	}
	deltaGo2, err := RunGoSemanticPreScan(engine, loaded2, true, true, false, allPaths, []string{"pkg/svc/iface.go"}, nil, 2)
	if err != nil {
		t.Fatalf("delta 2 RunGoSemanticPreScan() error = %v", err)
	}
	if deltaGo2.Pass1ScannedCount != 1 || deltaGo2.Pass5ScannedCount != 3 {
		t.Fatalf("digest-change Go counts = pass1:%d pass5:%d, want 1 and 3 (only pkg/svc)", deltaGo2.Pass1ScannedCount, deltaGo2.Pass5ScannedCount)
	}
	wantGo2, err := engine.PreScanGoPackageSemanticRootsWithWorkers(repoRoot, allPaths, 2)
	if err != nil {
		t.Fatalf("uncached go prescan #2 error = %v", err)
	}
	if !reflect.DeepEqual(deltaGo2.Roots, wantGo2) {
		t.Fatalf("digest-change GoPackageSemanticRoots != uncached:\ngot:  %#v\nwant: %#v", deltaGo2.Roots, wantGo2)
	}

	// 4. go.mod change invalidates cache cleanly.
	writeTestFile(t, filepath.Join(repoRoot, "go.mod"), "module example.com/renamed\n\ngo 1.24\n")
	newDigest, err := ComputeGoModDigest(repoRoot, allPaths)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := Load(cacheDir, testScopeID, repoRoot, newDigest, testParserVersion, testConfigDigest); ok {
		t.Fatal("Load() succeeded after go.mod change, want cache miss")
	}
}

func TestPrescanCacheKotlinSiblingInvalidationAndCorruptionFallback(t *testing.T) {
	t.Parallel()

	repoRoot := t.TempDir()
	cacheDir := t.TempDir()
	ktA := filepath.Join(repoRoot, "src", "A.kt")
	ktB := filepath.Join(repoRoot, "src", "B.kt")
	pyC := filepath.Join(repoRoot, "other", "c.py")
	writeTestFile(t, ktA, "package demo\nclass Alpha\n")
	writeTestFile(t, ktB, "package demo\nclass Beta\n")
	writeTestFile(t, pyC, "class Gamma:\n    pass\n")
	allPaths := []string{pyC, ktA, ktB}

	engine, err := parser.DefaultEngine()
	if err != nil {
		t.Fatal(err)
	}
	digest, err := ComputeGoModDigest(repoRoot, allPaths)
	if err != nil {
		t.Fatal(err)
	}
	cache := NewEmpty(testScopeID, repoRoot, digest, testParserVersion, testConfigDigest)
	if _, err := RunImportPreScan(engine, cache, false, false, false, allPaths, allPaths, nil, nil, 1); err != nil {
		t.Fatal(err)
	}
	if err := Save(cacheDir, cache); err != nil {
		t.Fatal(err)
	}

	// Editing A.kt must re-scan BOTH A.kt and sibling B.kt, but NOT c.py!
	writeTestFile(t, ktA, "package demo\nclass Alpha2\n")
	loaded, ok := Load(cacheDir, testScopeID, repoRoot, digest, testParserVersion, testConfigDigest)
	if !ok {
		t.Fatal("Load() = false, want hit")
	}
	res, err := RunImportPreScan(engine, loaded, true, true, true, allPaths, allPaths, []string{"src/A.kt"}, nil, 1)
	if err != nil {
		t.Fatal(err)
	}
	if res.ScannedCount != 2 {
		t.Fatalf("Kotlin change ScannedCount = %d, want 2 (A.kt + sibling B.kt, not c.py)", res.ScannedCount)
	}

	// Corrupt cache file returns cache miss cleanly.
	if err := os.WriteFile(CachePath(cacheDir, testScopeID, repoRoot), []byte("{bad json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := Load(cacheDir, testScopeID, repoRoot, digest, testParserVersion, testConfigDigest); ok {
		t.Fatal("Load() = true on corrupt cache, want false")
	}
}

func TestPrescanCacheKeyingAndValidationGuards(t *testing.T) {
	t.Parallel()

	repoRoot := t.TempDir()
	cacheDir := t.TempDir()
	writeTestFile(t, filepath.Join(repoRoot, "go.mod"), "module example.com/root\n\ngo 1.24\n")
	writeTestFile(t, filepath.Join(repoRoot, "sub", "go.mod"), "module example.com/sub\n\ngo 1.24\n")
	discovered := []string{
		filepath.Join(repoRoot, "go.mod"),
		filepath.Join(repoRoot, "sub", "go.mod"),
		filepath.Join(repoRoot, "a.go"),
	}
	goModRelPaths := ExtractGoModRelPaths(repoRoot, discovered)
	if !reflect.DeepEqual(goModRelPaths, []string{"go.mod", "sub/go.mod"}) {
		t.Fatalf("ExtractGoModRelPaths() = %#v, want [go.mod sub/go.mod]", goModRelPaths)
	}
	digestFromFull, err := ComputeGoModDigest(repoRoot, discovered)
	if err != nil {
		t.Fatal(err)
	}
	digestFromRels, err := ComputeGoModDigestForRelPaths(repoRoot, goModRelPaths)
	if err != nil {
		t.Fatal(err)
	}
	if digestFromFull != digestFromRels {
		t.Fatalf("ComputeGoModDigestForRelPaths() = %q != ComputeGoModDigest() = %q", digestFromRels, digestFromFull)
	}

	cache := NewEmpty("git:repo:demo", repoRoot, digestFromRels, "git-collector.v1;parsers=aaa;schema=111", testConfigDigest)
	cache.HeadCommitSHA = "commit-1"
	cache.GoModRelPaths = goModRelPaths
	cache.ImportNamesByRelPath["a.go"] = []string{"Alpha"}
	if err := Save(cacheDir, cache); err != nil {
		t.Fatalf("Save() error = %v", err)
	}

	// Matching ScopeID, ParserVersion, DiscoveryConfigDigest returns a hit.
	if got, ok := Load(cacheDir, "git:repo:demo", repoRoot, digestFromRels, "git-collector.v1;parsers=aaa;schema=111", testConfigDigest); !ok || got == nil {
		t.Fatalf("Load() matching = (%v, %v), want cache hit", got, ok)
	}
	// Different ScopeID (e.g. pinned ref) is isolated.
	if CachePath(cacheDir, "git:repo:demo", repoRoot) == CachePath(cacheDir, "git:repo:demo@v1", repoRoot) {
		t.Fatal("CachePath did not isolate distinct ScopeIDs")
	}
	if got, ok := Load(cacheDir, "git:repo:demo@v1", repoRoot, digestFromRels, "git-collector.v1;parsers=aaa;schema=111", testConfigDigest); ok || got != nil {
		t.Fatalf("Load() with different ScopeID = (%v, %v), want cache miss", got, ok)
	}
	// Mismatched ParserVersion misses.
	if got, ok := Load(cacheDir, "git:repo:demo", repoRoot, digestFromRels, "git-collector.v2;parsers=bbb;schema=111", testConfigDigest); ok || got != nil {
		t.Fatalf("Load() with mismatched ParserVersion = (%v, %v), want cache miss", got, ok)
	}
	// Mismatched DiscoveryConfigDigest misses.
	if got, ok := Load(cacheDir, "git:repo:demo", repoRoot, digestFromRels, "git-collector.v1;parsers=aaa;schema=111", testConfigDigestV2); ok || got != nil {
		t.Fatalf("Load() with mismatched DiscoveryConfigDigest = (%v, %v), want cache miss", got, ok)
	}

	// LoadForFencedFastPath hits when all guards pass.
	if got, ok := LoadForFencedFastPath(cacheDir, "git:repo:demo", repoRoot, "git-collector.v1;parsers=aaa;schema=111", testConfigDigest, "commit-1"); !ok || got == nil {
		t.Fatalf("LoadForFencedFastPath() = (%v, %v), want hit", got, ok)
	}
	// Empty baseline is rejected by LoadForFencedFastPath.
	if got, ok := LoadForFencedFastPath(cacheDir, "git:repo:demo", repoRoot, "git-collector.v1;parsers=aaa;schema=111", testConfigDigest, ""); ok || got != nil {
		t.Fatalf("LoadForFencedFastPath(empty baseline) = (%v, %v), want miss", got, ok)
	}
	// HasSymlinks == true is rejected by LoadForFencedFastPath.
	symCache := NewEmpty("git:repo:sym", repoRoot, digestFromRels, "git-collector.v1;parsers=aaa;schema=111", testConfigDigest)
	symCache.HeadCommitSHA = "commit-1"
	symCache.GoModRelPaths = goModRelPaths
	symCache.HasSymlinks = true
	if err := Save(cacheDir, symCache); err != nil {
		t.Fatal(err)
	}
	if got, ok := LoadForFencedFastPath(cacheDir, "git:repo:sym", repoRoot, "git-collector.v1;parsers=aaa;schema=111", testConfigDigest, "commit-1"); ok || got != nil {
		t.Fatalf("LoadForFencedFastPath(HasSymlinks=true) = (%v, %v), want miss", got, ok)
	}

	// Editing nested sub/go.mod invalidates LoadForFencedFastPath without walking the repo!
	writeTestFile(t, filepath.Join(repoRoot, "sub", "go.mod"), "module example.com/sub-v2\n\ngo 1.24\n")
	if got, ok := LoadForFencedFastPath(cacheDir, "git:repo:demo", repoRoot, "git-collector.v1;parsers=aaa;schema=111", testConfigDigest, "commit-1"); ok || got != nil {
		t.Fatalf("LoadForFencedFastPath() after nested sub/go.mod edit = (%v, %v), want miss", got, ok)
	}

	// Legacy v1 cache on disk misses cleanly.
	v1Path := CachePath(cacheDir, "git:repo:legacy", repoRoot)
	if err := os.WriteFile(v1Path, []byte(`{"version":1,"repo_root":"`+cleanRepoRoot(repoRoot)+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, ok := Load(cacheDir, "git:repo:legacy", repoRoot, digestFromRels, testParserVersion, testConfigDigest); ok || got != nil {
		t.Fatalf("Load() on v1 cache = (%v, %v), want miss", got, ok)
	}
}

func TestPrescanCacheInvalidatesOnFailedDeltaAndRevert(t *testing.T) {
	t.Parallel()

	engine, err := parser.DefaultEngine()
	if err != nil {
		t.Fatalf("DefaultEngine() error = %v", err)
	}

	repoRoot := t.TempDir()
	cacheDir := t.TempDir()
	writeTestFile(t, filepath.Join(repoRoot, "go.mod"), "module example.com/revertdemo\n\ngo 1.24\n")
	depPath := filepath.Join(repoRoot, "dep", "dep.go")
	writeTestFile(t, depPath, "package dep\ntype Client struct{}\nfunc (Client) Ping() {}\nfunc (Client) Pong() {}\n")
	fooPath := filepath.Join(repoRoot, "svc", "foo.go")
	barPath := filepath.Join(repoRoot, "svc", "bar.go")
	fooA := `package svc

import "example.com/revertdemo/dep"

type Provider interface{ Client() dep.Client }

func CallOld(p Provider) {
	p.Client().Ping()
}
`
	fooB := `package svc

import "example.com/revertdemo/dep"

type Provider interface{ Client() dep.Client }

func CallNew(p Provider) {
	p.Client().Pong()
}
`
	barA := "package svc\nfunc BarA() {}\n"
	writeTestFile(t, fooPath, fooA)
	writeTestFile(t, barPath, barA)

	allPaths := []string{depPath, fooPath, barPath}
	digest, err := ComputeGoModDigest(repoRoot, allPaths)
	if err != nil {
		t.Fatal(err)
	}

	// Step 1: Full scan at commit A (foo.go calls Ping via Provider.Client()).
	cacheA := NewEmpty(testScopeID, repoRoot, digest, testParserVersion, testConfigDigest)
	cacheA.HeadCommitSHA = "commit-A"
	if _, err := RunImportPreScan(engine, cacheA, false, false, false, allPaths, allPaths, nil, nil, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := RunGoSemanticPreScan(engine, cacheA, false, false, false, allPaths, nil, nil, 1); err != nil {
		t.Fatal(err)
	}
	if err := Save(cacheDir, cacheA); err != nil {
		t.Fatal(err)
	}

	// Step 2: Failed delta A->B modifies foo.go to call Pong and writes cache with HeadCommitSHA=commit-B.
	writeTestFile(t, fooPath, fooB)
	loadedB, ok := LoadForDelta(cacheDir, testScopeID, repoRoot, digest, testParserVersion, testConfigDigest, "commit-A")
	if !ok {
		t.Fatal("LoadForDelta(commit-A) = false, want hit")
	}
	if _, err := RunImportPreScan(engine, loadedB, true, true, true, allPaths, allPaths, []string{"svc/foo.go"}, nil, 1); err != nil {
		t.Fatal(err)
	}
	bGo, err := RunGoSemanticPreScan(engine, loadedB, true, true, true, allPaths, []string{"svc/foo.go"}, nil, 1)
	if err != nil {
		t.Fatal(err)
	}
	loadedB.HeadCommitSHA = "commit-B"
	if err := Save(cacheDir, loadedB); err != nil {
		t.Fatal(err)
	}

	// Step 3: Commit B failed (active stays commit-A). Commit C reverts foo.go back to fooA
	// and edits bar.go, so diff(A..C) reports changedRels = ["svc/bar.go"] only.
	writeTestFile(t, fooPath, fooA)
	writeTestFile(t, barPath, "package svc\nfunc BarC() {}\n")

	// (a) Fenced delta with expectedBaseline="commit-A" must miss because cache holds commit-B.
	if got, ok := LoadForDelta(cacheDir, testScopeID, repoRoot, digest, testParserVersion, testConfigDigest, "commit-A"); ok || got != nil {
		t.Fatalf("LoadForDelta(commit-A) on cache from failed commit-B = (%v, %v), want cache miss", got, ok)
	}

	// (a2) Fenced delta MUST reject a cache with empty HeadCommitSHA.
	emptyHeadCache := NewEmpty(testScopeID, repoRoot, digest, testParserVersion, testConfigDigest)
	emptyHeadDir := t.TempDir()
	if err := Save(emptyHeadDir, emptyHeadCache); err != nil {
		t.Fatal(err)
	}
	if got, ok := LoadForDelta(emptyHeadDir, testScopeID, repoRoot, digest, testParserVersion, testConfigDigest, "commit-A"); ok || got != nil {
		t.Fatalf("LoadForDelta(commit-A) on cache with empty HeadCommitSHA = (%v, %v), want cache miss", got, ok)
	}

	// (b) Even unfenced (expectedBaseline==""), per-file stat mismatch on svc/foo.go must force rescan
	// in BOTH RunImportPreScan AND RunGoSemanticPreScan (ImportFileStats must not mask GoFileStats).
	loadedUnfenced, ok := LoadForDelta(cacheDir, testScopeID, repoRoot, digest, testParserVersion, testConfigDigest, "")
	if !ok {
		t.Fatal("LoadForDelta(unfenced) = false, want hit for stat-validated incremental scan")
	}
	incImp, err := RunImportPreScan(engine, loadedUnfenced, true, true, false, allPaths, allPaths, []string{"svc/bar.go"}, nil, 1)
	if err != nil {
		t.Fatal(err)
	}
	incGo, err := RunGoSemanticPreScan(engine, loadedUnfenced, true, true, false, allPaths, []string{"svc/bar.go"}, nil, 1)
	if err != nil {
		t.Fatal(err)
	}
	if incGo.Pass1ScannedCount != 2 {
		t.Fatalf("incGo.Pass1ScannedCount = %d, want 2 (drifted svc/foo.go + changed svc/bar.go)", incGo.Pass1ScannedCount)
	}

	coldCache := NewEmpty(testScopeID, repoRoot, digest, testParserVersion, testConfigDigest)
	coldImp, err := RunImportPreScan(engine, coldCache, false, false, false, allPaths, allPaths, nil, nil, 1)
	if err != nil {
		t.Fatal(err)
	}
	coldGo, err := RunGoSemanticPreScan(engine, coldCache, false, false, false, allPaths, nil, nil, 1)
	if err != nil {
		t.Fatal(err)
	}
	if reflect.DeepEqual(coldGo.Roots, bGo.Roots) {
		t.Fatalf("test fixture invariant violated: fooA and fooB produced identical GoPackageSemanticRoots (%#v)", coldGo.Roots)
	}
	if !reflect.DeepEqual(incImp.ImportsMap, coldImp.ImportsMap) {
		t.Fatalf("ImportsMap mismatch after failed delta + revert:\ngot:  %#v\nwant: %#v", incImp.ImportsMap, coldImp.ImportsMap)
	}
	if !reflect.DeepEqual(incGo.Roots, coldGo.Roots) {
		t.Fatalf("GoPackageSemanticRoots mismatch after failed delta + revert:\ngot:  %#v\nwant: %#v", incGo.Roots, coldGo.Roots)
	}
}

func TestPrescanCacheSHA256HealingAndSameSizeSameMtimeDetection(t *testing.T) {
	t.Parallel()

	engine, err := parser.DefaultEngine()
	if err != nil {
		t.Fatal(err)
	}

	repoRoot := t.TempDir()
	cacheDir := t.TempDir()
	writeTestFile(t, filepath.Join(repoRoot, "go.mod"), "module example.com/sha256demo\n\ngo 1.24\n")
	aPath := filepath.Join(repoRoot, "a.go")
	bPath := filepath.Join(repoRoot, "b.go")
	writeTestFile(t, aPath, "package demo\nfunc Alpha() {}\n")
	writeTestFile(t, bPath, "package demo\nfunc Beta1() {}\n")
	allPaths := []string{aPath, bPath}

	digest, err := ComputeGoModDigest(repoRoot, allPaths)
	if err != nil {
		t.Fatal(err)
	}

	cache := NewEmpty(testScopeID, repoRoot, digest, testParserVersion, testConfigDigest)
	cache.HeadCommitSHA = "commit-1"
	if _, err := RunImportPreScan(engine, cache, false, false, false, allPaths, allPaths, nil, nil, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := RunGoSemanticPreScan(engine, cache, false, false, false, allPaths, nil, nil, 1); err != nil {
		t.Fatal(err)
	}
	if cache.ImportFileStats["a.go"].SHA256 == "" || cache.GoFileStats["a.go"].SHA256 == "" {
		t.Fatalf("expected non-empty SHA256 in FileStats: imp=%+v go=%+v", cache.ImportFileStats["a.go"], cache.GoFileStats["a.go"])
	}
	if err := Save(cacheDir, cache); err != nil {
		t.Fatal(err)
	}

	// 1. Mtime-only touch on a.go (unfenced): SHA-256 matches -> heals mtime with 0 re-scans!
	newTime := time.Now().Add(2 * time.Hour).Truncate(time.Second)
	if err := os.Chtimes(aPath, newTime, newTime); err != nil {
		t.Fatal(err)
	}
	loaded, ok := LoadForDelta(cacheDir, testScopeID, repoRoot, digest, testParserVersion, testConfigDigest, "")
	if !ok {
		t.Fatal("LoadForDelta() = false, want hit")
	}
	impRes, err := RunImportPreScan(engine, loaded, true, true, false, allPaths, allPaths, nil, nil, 1)
	if err != nil {
		t.Fatal(err)
	}
	goRes, err := RunGoSemanticPreScan(engine, loaded, true, true, false, allPaths, nil, nil, 1)
	if err != nil {
		t.Fatal(err)
	}
	if impRes.ScannedCount != 0 || goRes.Pass1ScannedCount != 0 {
		t.Fatalf("mtime-only touch rescanned files: imp=%d goPass1=%d, want 0 and 0", impRes.ScannedCount, goRes.Pass1ScannedCount)
	}
	if loaded.ImportFileStats["a.go"].MtimeUnixNano != newTime.UnixNano() {
		t.Fatalf("ImportFileStats[a.go].MtimeUnixNano = %d, want healed %d", loaded.ImportFileStats["a.go"].MtimeUnixNano, newTime.UnixNano())
	}
	if loaded.GoFileStats["a.go"].MtimeUnixNano != newTime.UnixNano() {
		t.Fatalf("GoFileStats[a.go].MtimeUnixNano = %d, want healed %d", loaded.GoFileStats["a.go"].MtimeUnixNano, newTime.UnixNano())
	}
	if err := Save(cacheDir, loaded); err != nil {
		t.Fatal(err)
	}

	// 2. Same-size, same-mtime content change on b.go on a fenced delta MUST be re-scanned!
	bInfo, err := os.Stat(bPath)
	if err != nil {
		t.Fatal(err)
	}
	origModTime := bInfo.ModTime()
	origSize := bInfo.Size()
	writeTestFile(t, bPath, "package demo\nfunc Beta2() {}\n") // exact same byte length
	if err := os.Chtimes(bPath, origModTime, origModTime); err != nil {
		t.Fatal(err)
	}
	newBInfo, err := os.Stat(bPath)
	if err != nil {
		t.Fatal(err)
	}
	if newBInfo.Size() != origSize || !newBInfo.ModTime().Equal(origModTime) {
		t.Fatalf("fixture invariant failed: size %d vs %d, mtime %v vs %v", newBInfo.Size(), origSize, newBInfo.ModTime(), origModTime)
	}

	loadedFenced, ok := LoadForDelta(cacheDir, testScopeID, repoRoot, digest, testParserVersion, testConfigDigest, "commit-1")
	if !ok {
		t.Fatal("LoadForDelta(commit-1) = false, want hit")
	}
	impFenced, err := RunImportPreScan(engine, loadedFenced, true, true, true, allPaths, allPaths, []string{"b.go"}, nil, 1)
	if err != nil {
		t.Fatal(err)
	}
	goFenced, err := RunGoSemanticPreScan(engine, loadedFenced, true, true, true, allPaths, []string{"b.go"}, nil, 1)
	if err != nil {
		t.Fatal(err)
	}
	if impFenced.ScannedCount != 1 || goFenced.Pass1ScannedCount != 1 {
		t.Fatalf("same-size same-mtime fenced delta counts = imp:%d goPass1:%d, want 1 and 1", impFenced.ScannedCount, goFenced.Pass1ScannedCount)
	}
	if _, ok := impFenced.ImportsMap["Beta2"]; !ok {
		t.Fatalf("ImportsMap missing updated symbol Beta2: %#v", impFenced.ImportsMap)
	}
	if _, ok := impFenced.ImportsMap["Beta1"]; ok {
		t.Fatalf("ImportsMap still contains stale symbol Beta1: %#v", impFenced.ImportsMap)
	}
}

func TestRepoCacheUpdateDiscoveredPreScanRelPaths(t *testing.T) {
	t.Parallel()

	repoRoot := cleanRepoRoot(t.TempDir())
	cache := NewEmpty(testScopeID, repoRoot, "d", testParserVersion, testConfigDigest)
	cache.SetDiscoveredPreScanAbsPaths([]string{
		filepath.Join(repoRoot, "z.go"),
		filepath.Join(repoRoot, "a.go"),
		filepath.Join(repoRoot, "del.go"),
		filepath.Join(repoRoot, "grow.go"),
	})
	if got, want := cache.DiscoveredPreScanRelPaths, []string{"a.go", "del.go", "grow.go", "z.go"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("SetDiscoveredPreScanAbsPaths() = %#v, want %#v", got, want)
	}

	cache.UpdateDiscoveredPreScanRelPaths(
		[]string{"del.go", "a.go"},
		[]string{filepath.Join(repoRoot, "a.go"), filepath.Join(repoRoot, "b.go")},
		[]string{filepath.Join(repoRoot, "grow.go")},
	)
	if got, want := cache.DiscoveredPreScanRelPaths, []string{"a.go", "b.go", "z.go"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("UpdateDiscoveredPreScanRelPaths() = %#v, want %#v", got, want)
	}
}
