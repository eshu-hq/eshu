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
)

// Single-producer guard for deployment_mapping (#10823 S3, proof-only).
//
// A deployment_mapping reducer work item enters the queue one way in
// production: the git collector emits one shared_followup fact per
// repository whose payload sets reducer_domain to deployment_mapping
// (deploymentMappingFactEnvelope in
// go/internal/collector/repo/git/followup_facts.go, sent from streamFacts),
// and this package's BuildReducerIntent (reducer_intent.go) converts that
// fact — via reducer_domain or the shared_domain spelling — into the
// ReducerIntent the queue consumes. The claim-fenced relationship
// activation keys off exactly that one claimed item per scope generation,
// so a second producer would create a second activation authority the
// retention contract does not account for.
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
// Exactly one production producer is authorized. Two matches are exempt
// because they do not enqueue work: go/internal/ifa/ is the conformance
// cassette layer (imported by cmd/ifa and tests, never by the collector,
// ingester, or reducer binaries), and the platformfam canonical writer
// stamps reducer_domain on the platform_materialization fact the
// deployment_mapping handler itself writes as output, not on a
// shared_followup fact that re-enters BuildReducerIntent.
//
// Limits: this is a text scan, like the resolved_relationships writers
// guard. A domain assembled at runtime (concatenation, a variable holding
// the string, a payload built by reflection) passes it; review any new
// code that builds followup payloads dynamically.

const authorizedDeploymentMappingProducer = "go/internal/collector/repo/git/followup_facts.go"

var deploymentMappingProducerExemptions = []string{
	"go/internal/reducer/platformfam/platform_materialization_writer.go",
}

const deploymentMappingExemptPrefix = "go/internal/ifa/"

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
// violation in files (display name to source). The authorized producer must
// appear exactly once: a scan that finds no producer is broken, not clean.
func scanDeploymentMappingProducers(files map[string]string) []string {
	var violations []string
	authorized := 0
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
		case deploymentMappingSourceMatches(name, authorizedDeploymentMappingProducer):
			authorized += count
		case strings.HasPrefix(rel, deploymentMappingExemptPrefix):
			// Conformance cassettes only; see the guard header.
		case isDeploymentMappingExempt(name):
			// Handler output stamp; see the guard header.
		default:
			violations = append(violations, rel+": unauthorized deployment_mapping producer spelling")
		}
	}
	if authorized != 1 {
		violations = append(violations, authorizedDeploymentMappingProducer+
			": authorized deployment_mapping producer appears "+strconv.Itoa(authorized)+" times, want exactly 1")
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
// outside the one authorized producer can enqueue deployment_mapping work,
// or when the authorized producer spelling disappears.
func TestDeploymentMappingHasSingleProducer(t *testing.T) {
	t.Parallel()

	files := deploymentMappingGoSources(t)
	if len(files) == 0 {
		t.Fatal("no deployment_mapping sources scanned; the scan is broken, not the code")
	}
	if violations := scanDeploymentMappingProducers(files); len(violations) > 0 {
		t.Fatalf("deployment_mapping gained a producer outside %s; the claim-fenced activation "+
			"and the #10823 retention contract assume a single producer:\n  %s",
			authorizedDeploymentMappingProducer, strings.Join(violations, "\n  "))
	}
}

// TestDeploymentMappingProducerGuardBitesOnPlantedProducers is the seeded
// RED/GREEN pair: the authorized producer alone passes, and every planted
// second producer spelling fails.
func TestDeploymentMappingProducerGuardBitesOnPlantedProducers(t *testing.T) {
	t.Parallel()

	authorized := "package git\nfunc deploymentMappingFactEnvelope() {\n" +
		"\tpayload := map[string]any{\"reducer_domain\": \"deployment_mapping\"}\n\t_ = payload\n}\n"
	clean := map[string]string{authorizedDeploymentMappingProducer: authorized}
	if got := scanDeploymentMappingProducers(clean); len(got) != 0 {
		t.Fatalf("authorized producer alone flagged: %v", got)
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
			authorizedDeploymentMappingProducer:       authorized,
			"go/internal/collector/other/producer.go": src,
		}
		if got := scanDeploymentMappingProducers(files); len(got) == 0 {
			t.Errorf("%s was not flagged", label)
		}
	}

	// The authorized producer spelled twice, or missing entirely, also
	// fails: the guard must not pass vacuously.
	if got := scanDeploymentMappingProducers(map[string]string{
		authorizedDeploymentMappingProducer: authorized + authorized,
	}); len(got) == 0 {
		t.Error("authorized producer spelled twice was not flagged")
	}
	if got := scanDeploymentMappingProducers(map[string]string{
		"go/internal/collector/repo/git/other.go": "package git\nconst x = 1\n",
	}); len(got) == 0 {
		t.Error("missing authorized producer was not flagged")
	}

	// The exempt handler stamp and conformance cassettes stay clean beside
	// the authorized producer.
	exempt := map[string]string{
		authorizedDeploymentMappingProducer:                                  authorized,
		"go/internal/reducer/platformfam/platform_materialization_writer.go": "package x\nvar p = map[string]any{\"reducer_domain\": string(reducercontract.DomainDeploymentMapping)}\n",
		"go/internal/ifa/some_catalog.go":                                    "package ifa\nvar f = familyFollowupFact(\"deployment_mapping\", \"deployment:repo-1\")\n",
	}
	if got := scanDeploymentMappingProducers(exempt); len(got) != 0 {
		t.Fatalf("exempt non-producers flagged: %v", got)
	}

	// Producer spellings inside Go comments are prose, not producers.
	commentOnly := map[string]string{
		authorizedDeploymentMappingProducer: authorized,
		"go/internal/collector/other/note.go": "package x\n" +
			"// ReducerIntent{Domain: \"deployment_mapping\"} is documented here and must not count\n" +
			"// \"reducer_domain\": \"deployment_mapping\" likewise\n",
	}
	if got := scanDeploymentMappingProducers(commentOnly); len(got) != 0 {
		t.Fatalf("comment-only producer spellings flagged: %v", got)
	}
}
