// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runtime

import (
	"go/scanner"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/collector/gitsatellite"
)

// Single-producer guard for deployment_mapping (#10823 S3, proof-only; updated
// for the pure-Go core + Git satellite boundary in #13355).
//
// A deployment_mapping reducer work item enters the queue one way in
// production: the external eshu-collector-git satellite emits one
// shared_followup fact per repository whose payload sets reducer_domain to
// deployment_mapping (admitted through gitsatellite.DefaultContract()), and
// this package's BuildReducerIntent (reducer_intent.go) converts that fact —
// via reducer_domain or the shared_domain spelling — into the ReducerIntent
// the queue consumes. The claim-fenced relationship activation keys off
// exactly that one claimed item per scope generation, so any in-tree producer
// in go/internal would create a second activation authority the retention
// contract does not account for.
//
// The guard scans every non-test Go source under go/internal for the
// spellings that would produce deployment_mapping work:
//
//   - a reducer_domain or shared_domain payload entry set to the literal
//     "deployment_mapping" or to string(...DomainDeploymentMapping),
//   - a generic followup-fact helper invoked with "deployment_mapping", and
//   - a ReducerIntent literal carrying DomainDeploymentMapping or the
//     literal "deployment_mapping".
//
// Go comments are stripped with the Go scanner before scanning, so a
// producer spelling in prose does not count.
//
// Zero active in-tree producers are authorized. Two matches are exempt
// because they do not enqueue work: go/internal/ifa/ is the conformance
// cassette layer (imported by cmd/ifa and tests, never by the collector,
// ingester, or reducer binaries), and the platformfam canonical writer
// stamps reducer_domain on the platform_materialization fact the
// deployment_mapping handler itself writes as output, not on a
// shared_followup fact that re-enters BuildReducerIntent. That exempt stamp
// also serves as the live non-vacuity anchor proving the scanner and regexes
// still match real tree sources. While the legacy in-tree git collector
// package awaits Wave 3A-3 deletion, its retired followup_facts.go may appear
// at most once (0 once deleted).
//
// Limits: this is a text scan, like the resolved_relationships writers
// guard. A domain assembled at runtime (concatenation, a variable holding
// the string, a payload built by reflection) passes it; review any new
// code that builds followup payloads dynamically.

const (
	deploymentMappingExemptOutputStamp   = "go/internal/reducer/platformfam/platform_materialization_writer.go"
	deploymentMappingExemptPrefix        = "go/internal/ifa/"
	legacyRetiredDeploymentMappingSource = "go/internal/collector/repo/git/followup_facts.go"
)

var deploymentMappingProducerExemptions = []string{
	deploymentMappingExemptOutputStamp,
}

var deploymentMappingProducerPatterns = []*regexp.Regexp{
	regexp.MustCompile(`"(?:reducer_domain|shared_domain)"\s*:\s*"deployment_mapping"`),
	regexp.MustCompile(`"(?:reducer_domain|shared_domain)"\s*:\s*string\([\w.]*DomainDeploymentMapping\)`),
	regexp.MustCompile(`(?i)followupfact\([^)]*"deployment_mapping"`),
	regexp.MustCompile(`(?s)ReducerIntent\{[^}]*?(?:DomainDeploymentMapping|"deployment_mapping")`),
}

func deploymentMappingSourceMatches(name, file string) bool {
	slashed := filepath.ToSlash(name)
	return slashed == file || strings.HasSuffix(slashed, "/"+file)
}

func deploymentMappingRelPath(name string) string {
	slashed := filepath.ToSlash(name)
	if i := strings.Index(slashed, "go/internal/"); i >= 0 {
		return slashed[i:]
	}
	return slashed
}

// stripDeploymentMappingGoComments blanks every Go comment with the Go
// scanner, matching stripGoComments in the resolved_relationships writers
// guard: a "//" inside a string literal does not start a comment, and a
// producer spelling inside a comment does not count. Newlines are kept.
func stripDeploymentMappingGoComments(src string) string {
	b := []byte(src)
	fset := token.NewFileSet()
	file := fset.AddFile("", fset.Base(), len(b))
	var scan scanner.Scanner
	scan.Init(file, b, nil, scanner.ScanComments)
	for {
		pos, tok, lit := scan.Scan()
		if tok == token.EOF {
			break
		}
		if tok != token.COMMENT {
			continue
		}
		start := file.Offset(pos)
		for i := start; i < start+len(lit) && i < len(b); i++ {
			if b[i] != '\n' {
				b[i] = ' '
			}
		}
	}
	return string(b)
}

// scanDeploymentMappingProducers returns every unauthorized producer
// violation in files (display name to source). Zero active in-tree producers
// are permitted (the sole producer is the external eshu-collector-git
// satellite); the exempt output stamp must still match at least once so a
// broken scanner cannot pass vacuously.
func scanDeploymentMappingProducers(files map[string]string) []string {
	var violations []string
	legacyMatches := 0
	exemptStampMatches := 0
	for name, src := range files {
		src = stripDeploymentMappingGoComments(src)
		rel := deploymentMappingRelPath(name)
		count := 0
		for _, pattern := range deploymentMappingProducerPatterns {
			count += len(pattern.FindAllStringIndex(src, -1))
		}
		if count == 0 {
			continue
		}
		switch {
		case deploymentMappingSourceMatches(name, legacyRetiredDeploymentMappingSource):
			legacyMatches += count
		case strings.HasPrefix(rel, deploymentMappingExemptPrefix):
			// Conformance cassettes only; see the guard header.
		case isDeploymentMappingExempt(name):
			// Handler output stamp; see the guard header.
			exemptStampMatches += count
		default:
			violations = append(violations, rel+": unauthorized deployment_mapping producer spelling")
		}
	}
	if legacyMatches > 1 {
		violations = append(violations, legacyRetiredDeploymentMappingSource+
			": legacy deployment_mapping producer appears "+strconv.Itoa(legacyMatches)+" times, want at most 1")
	}
	if exemptStampMatches == 0 {
		violations = append(violations, deploymentMappingExemptOutputStamp+
			": exempt handler stamp matched 0 times; scanner or patterns may be broken")
	}
	sort.Strings(violations)
	return violations
}

func isDeploymentMappingExempt(name string) bool {
	for _, file := range deploymentMappingProducerExemptions {
		if deploymentMappingSourceMatches(name, file) {
			return true
		}
	}
	return false
}

// deploymentMappingGoSources reads every non-test Go file under go/internal
// that could spell a deployment_mapping producer.
func deploymentMappingGoSources(t *testing.T) map[string]string {
	t.Helper()
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller(0) failed")
	}
	internalRoot := filepath.Join(filepath.Dir(thisFile), "..", "..")
	files := map[string]string{}
	err := filepath.WalkDir(internalRoot, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if name := entry.Name(); name == "vendor" || name == "testdata" || strings.HasPrefix(name, ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if strings.Contains(string(src), "deployment_mapping") || strings.Contains(string(src), "DomainDeploymentMapping") {
			files[path] = string(src)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", internalRoot, err)
	}
	return files
}

// TestDeploymentMappingHasSingleProducer fails when any non-test Go source
// under go/internal can enqueue deployment_mapping work (the sole producer is
// the external eshu-collector-git satellite admitted via
// gitsatellite.DefaultContract()), or when the scanner stops matching the
// known exempt stamp.
func TestDeploymentMappingHasSingleProducer(t *testing.T) {
	t.Parallel()

	var satelliteDeclaresSharedFollowup bool
	for _, fact := range gitsatellite.DefaultContract().Facts {
		if fact.Kind == "shared_followup" {
			satelliteDeclaresSharedFollowup = true
			break
		}
	}
	if !satelliteDeclaresSharedFollowup {
		t.Fatal("gitsatellite.DefaultContract() does not declare shared_followup; external git satellite is the sole authorized deployment_mapping producer")
	}

	files := deploymentMappingGoSources(t)
	if len(files) == 0 {
		t.Fatal("no deployment_mapping sources scanned; the scan is broken, not the code")
	}
	if violations := scanDeploymentMappingProducers(files); len(violations) > 0 {
		t.Fatalf("deployment_mapping gained an unauthorized in-tree producer; the claim-fenced activation "+
			"and the #10823 retention contract assume a single satellite producer:\n  %s",
			strings.Join(violations, "\n  "))
	}
}

// TestDeploymentMappingProducerGuardBitesOnPlantedProducers is the seeded
// RED/GREEN pair: a clean pure-Go core with only the exempt output stamp
// passes, and every planted in-tree producer spelling fails.
func TestDeploymentMappingProducerGuardBitesOnPlantedProducers(t *testing.T) {
	t.Parallel()

	exemptStamp := "package platformfam\nvar p = map[string]any{\"reducer_domain\": string(reducercontract.DomainDeploymentMapping)}\n"
	clean := map[string]string{deploymentMappingExemptOutputStamp: exemptStamp}
	if got := scanDeploymentMappingProducers(clean); len(got) != 0 {
		t.Fatalf("clean exempt-only core flagged: %v", got)
	}

	planted := map[string]string{
		"second literal producer": "package x\nvar p = map[string]any{\"reducer_domain\": \"deployment_mapping\"}\n",
		"shared_domain spelling":  "package x\nvar p = map[string]any{\"shared_domain\": \"deployment_mapping\"}\n",
		"typed constant producer": "package x\nvar p = map[string]any{\"reducer_domain\": string(reducercontract.DomainDeploymentMapping)}\n",
		"generic followup helper": "package x\nvar f = someFollowupFact(\"deployment_mapping\", \"deployment:repo-1\")\n",
		"direct intent literal":   "package x\nvar i = ReducerIntent{Domain: reducer.DomainDeploymentMapping, EntityKey: \"deployment:repo-1\"}\n",
		"direct intent string":    "package x\nvar i = ReducerIntent{Domain: \"deployment_mapping\", EntityKey: \"deployment:repo-1\"}\n",
	}
	for label, src := range planted {
		files := map[string]string{
			deploymentMappingExemptOutputStamp:          exemptStamp,
			"go/internal/collector/githost/producer.go": src,
		}
		if got := scanDeploymentMappingProducers(files); len(got) == 0 {
			t.Errorf("%s was not flagged", label)
		}
	}

	// Duplicate legacy spelling or missing exempt anchor also fails: the guard
	// must not pass vacuously.
	legacyProducer := "package git\nfunc deploymentMappingFactEnvelope() {\n" +
		"\tpayload := map[string]any{\"reducer_domain\": \"deployment_mapping\"}\n\t_ = payload\n}\n"
	if got := scanDeploymentMappingProducers(map[string]string{
		deploymentMappingExemptOutputStamp:   exemptStamp,
		legacyRetiredDeploymentMappingSource: legacyProducer + legacyProducer,
	}); len(got) == 0 {
		t.Error("legacy producer spelled twice was not flagged")
	}
	if got := scanDeploymentMappingProducers(map[string]string{
		"go/internal/collector/githost/other.go": "package githost\nconst x = 1\n",
	}); len(got) == 0 {
		t.Error("missing exempt anchor was not flagged (vacuous scan)")
	}

	// The exempt handler stamp and conformance cassettes stay clean.
	exempt := map[string]string{
		deploymentMappingExemptOutputStamp: exemptStamp,
		"go/internal/ifa/some_catalog.go":  "package ifa\nvar f = familyFollowupFact(\"deployment_mapping\", \"deployment:repo-1\")\n",
	}
	if got := scanDeploymentMappingProducers(exempt); len(got) != 0 {
		t.Fatalf("exempt non-producers flagged: %v", got)
	}

	// Producer spellings inside Go comments are prose, not producers.
	commentOnly := map[string]string{
		deploymentMappingExemptOutputStamp: exemptStamp,
		"go/internal/collector/other/note.go": "package x\n" +
			"// ReducerIntent{Domain: \"deployment_mapping\"} is documented here and must not count\n" +
			"// \"reducer_domain\": \"deployment_mapping\" likewise\n",
	}
	if got := scanDeploymentMappingProducers(commentOnly); len(got) != 0 {
		t.Fatalf("comment-only producer spellings flagged: %v", got)
	}
}
