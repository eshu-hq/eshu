// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package servicecatalog

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/contract/readiness"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

// runtimeSurfaceWritePattern matches a Cypher write that creates the surface
// GraphServiceRuntimeInstanceLoader reads: a WorkloadInstance node, or a
// RUNS_ON edge out of one.
var runtimeSurfaceWritePattern = regexp.MustCompile(
	`(?:MERGE|CREATE)\s*\(\w*:WorkloadInstance\b|(?:MERGE|CREATE)\s*\([^()]*\)\s*-\s*\[\w*:RUNS_ON\b`,
)

// runtimeWriterClass is the decision for one source file that writes the
// runtime surface: either it is a producer whose queue domain the fence waits
// on, or it is excluded with a reason. An exclusion that rests on "no
// production caller" lists the symbols that must stay unreferenced, so the
// reason is checked, not just stated.
type runtimeWriterClass struct {
	producer reducercontract.Domain
	// sharedIntentProducer is the shared_projection_intents projection domain
	// whose pending RUNS_ON intents the fence waits on (#8169).
	sharedIntentProducer reducercontract.Domain
	excluded             string
	mustNotBeReferenced  []string
}

// runtimeWriterClasses is the enumerated producer set of the #7816 fence, by
// source file relative to the go module root. Every file the scan finds must
// be here and every entry must still be found.
var runtimeWriterClasses = map[string]runtimeWriterClass{
	"internal/reducer/workload/materializer_templates.go": {
		producer: reducercontract.DomainWorkloadMaterialization,
	},
	// The repo_dependency shared projection (edge/writer/writer.go, evidence
	// source resolver/cross-repo) adds RUNS_ON to an existing WorkloadInstance.
	// Its queue is shared_projection_intents, so the fence waits on its pending
	// RUNS_ON intents (#8169).
	"internal/storage/cypher/canonical/node/relationships_edges.go": {
		sharedIntentProducer: reducercontract.DomainRepoDependency,
	},
	"internal/storage/cypher/canonical.go": {
		excluded: "BuildCanonicalWorkloadInstanceUpsert and BuildCanonicalRuntimePlatformUpsert " +
			"have no production caller",
		mustNotBeReferenced: []string{
			"BuildCanonicalWorkloadInstanceUpsert",
			"BuildCanonicalRuntimePlatformUpsert",
		},
	},
	"tools/cmd/ifa/materialize_workload_endpoints.go": {
		excluded: "Ifá conformance harness seeding a test graph, not a reducer runtime path",
	},
	"internal/conformance/backend/corpus_answer_truth.go": {
		excluded: "backend-conformance corpus seeder, not a reducer runtime path",
	},
	"internal/conformance/backend/corpus_value_flow.go": {
		excluded: "backend-conformance corpus seeder, not a reducer runtime path",
	},
	// workload_cloud_relationship_materialization creates missing WorkloadInstance
	// nodes only under already-materialized Workload nodes and runs under AWS
	// cloud scopes (not repository scopes queried by RuntimeProducerStatesQuery),
	// with no RUNS_ON edges (#12221).
	"internal/reducer/workloadinstance/cloud_provenance_writer.go": {
		excluded: "cloud-scoped AWS provenance writer (workload_cloud_relationship_materialization); runs under AWS scopes after Workload nodes exist and writes no RUNS_ON edges",
	},
	// Layer 0 contract holding RUNS_ON replay-group templates for verification
	// only; it writes nothing itself.
	"internal/contract/graph/write/verify.go": {
		excluded: "Layer 0 verification helper carrying RUNS_ON cypher templates for IsWorkloadRunsOnReplayGroup; not a reducer runtime writer",
	},
}

// goModuleRoot is the go/ module root relative to this package directory.
const goModuleRoot = "../../.."

// scanRuntimeSurfaceWriters returns every non-test Go file under root that
// writes the runtime surface, as slash paths relative to root.
func scanRuntimeSurfaceWriters(t *testing.T, root string) []string {
	t.Helper()
	var found []string
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if entry.Name() == "testdata" || entry.Name() == "vendor" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if runtimeSurfaceWritePattern.Match(content) {
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			found = append(found, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		t.Fatalf("scan %s: %v", root, err)
	}
	sort.Strings(found)
	return found
}

// referencingFiles returns the non-test Go files under root, other than
// owner, that mention symbol.
func referencingFiles(t *testing.T, root, owner, symbol string) []string {
	t.Helper()
	var refs []string
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if filepath.ToSlash(rel) == owner {
			return nil
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if strings.Contains(string(content), symbol) {
			refs = append(refs, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		t.Fatalf("scan references to %s: %v", symbol, err)
	}
	return refs
}

// runtimeProducerSetProblems compares the writers found under root with the
// classification table and the fence's producer domains.
func runtimeProducerSetProblems(
	t *testing.T,
	root string,
	classes map[string]runtimeWriterClass,
	producers []reducercontract.Domain,
	sharedProducers []reducercontract.Domain,
) []string {
	t.Helper()
	var problems []string
	found := scanRuntimeSurfaceWriters(t, root)
	for _, path := range found {
		if _, ok := classes[path]; !ok {
			problems = append(problems, "unclassified runtime-surface writer "+path+
				": add its queue domain to runtimeProducerDomains or classify it in runtimeWriterClasses with a reason")
		}
	}
	tabled := make([]string, 0, len(classes))
	for path := range classes {
		tabled = append(tabled, path)
	}
	sort.Strings(tabled)
	fenced := map[reducercontract.Domain]bool{}
	sharedFenced := map[reducercontract.Domain]bool{}
	for _, path := range tabled {
		class := classes[path]
		if !slices.Contains(found, path) {
			problems = append(problems, "stale classification "+path+": it no longer writes the runtime surface")
		}
		switch {
		case class.producer != "":
			fenced[class.producer] = true
			if !slices.Contains(producers, class.producer) {
				problems = append(problems, "producer domain "+string(class.producer)+" of "+path+" is not in runtimeProducerDomains")
			}
		case class.sharedIntentProducer != "":
			sharedFenced[class.sharedIntentProducer] = true
			if !slices.Contains(sharedProducers, class.sharedIntentProducer) {
				problems = append(problems, "shared intent producer domain "+string(class.sharedIntentProducer)+" of "+path+
					" is not in readiness.RuntimeSharedIntentProducerDomainNames")
			}
		case strings.TrimSpace(class.excluded) == "":
			problems = append(problems, "classification "+path+" names neither a producer domain nor an exclusion reason")
		}
		for _, symbol := range class.mustNotBeReferenced {
			if refs := referencingFiles(t, root, path, symbol); len(refs) > 0 {
				problems = append(problems, "exclusion of "+path+" claims "+symbol+" has no production caller, but "+strings.Join(refs, ", ")+" reference it")
			}
		}
	}
	for _, producer := range producers {
		if !fenced[producer] {
			problems = append(problems, "runtimeProducerDomains entry "+string(producer)+" has no classified writer")
		}
	}
	for _, producer := range sharedProducers {
		if !sharedFenced[producer] {
			problems = append(problems, "readiness.RuntimeSharedIntentProducerDomainNames entry "+string(producer)+" has no classified writer")
		}
	}
	return problems
}

// TestRuntimeProducerSetCoversEveryRuntimeWriter is the #7816 drift guard
// (GREEN on the real tree): every source file that writes a WorkloadInstance
// node or RUNS_ON edge is either a fenced producer or excluded with a reason.
func TestRuntimeProducerSetCoversEveryRuntimeWriter(t *testing.T) {
	t.Parallel()

	sharedNames := readiness.RuntimeSharedIntentProducerDomainNames()
	sharedProducers := make([]reducercontract.Domain, len(sharedNames))
	for i, name := range sharedNames {
		sharedProducers[i] = reducercontract.Domain(name)
	}
	if problems := runtimeProducerSetProblems(t, goModuleRoot, runtimeWriterClasses,
		RuntimeProducerDomains(), sharedProducers); len(problems) > 0 {
		t.Fatalf("runtime producer set drifted from source:\n  %s", strings.Join(problems, "\n  "))
	}
}

// TestRuntimeProducerSetGuardFailsOnSeededDrift is the seeded RED half: a
// planted new writer, a planted caller of an excluded builder, and a producer
// domain dropped from the fence each make the guard report a problem.
func TestRuntimeProducerSetGuardFailsOnSeededDrift(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	write := func(rel, content string) {
		t.Helper()
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("internal/reducer/workload/materializer_templates.go", "package reducer\nconst q = `MERGE (i:WorkloadInstance {id: row.instance_id})`\n")
	write("internal/storage/cypher/canonical.go", "package cypher\nconst q = `MERGE (i)-[rel:RUNS_ON {identity_key: 'canonical'}]->(p)`\nfunc BuildCanonicalWorkloadInstanceUpsert() {}\n")
	write("internal/storage/cypher/canonical/node/relationships_edges.go", "package cypher\nconst q = `MERGE (i)-[rel:RUNS_ON {identity_key: 'canonical'}]->(p)`\n")
	classes := map[string]runtimeWriterClass{
		"internal/reducer/workload/materializer_templates.go":           runtimeWriterClasses["internal/reducer/workload/materializer_templates.go"],
		"internal/storage/cypher/canonical.go":                          runtimeWriterClasses["internal/storage/cypher/canonical.go"],
		"internal/storage/cypher/canonical/node/relationships_edges.go": runtimeWriterClasses["internal/storage/cypher/canonical/node/relationships_edges.go"],
	}
	producers := []reducercontract.Domain{reducercontract.DomainWorkloadMaterialization}
	shared := []reducercontract.Domain{reducercontract.DomainRepoDependency}
	if problems := runtimeProducerSetProblems(t, root, classes, producers, shared); len(problems) > 0 {
		t.Fatalf("clean seeded tree reported problems: %v", problems)
	}

	cases := map[string]struct {
		seed      func()
		producers []reducercontract.Domain
		shared    []reducercontract.Domain
		want      string
	}{
		"new writer": {
			seed: func() {
				write("internal/reducer/newfamily/writer.go", "package newfamily\nconst q = `UNWIND $rows AS row\nMERGE (instance:WorkloadInstance {id: row.id})`\n")
			},
			producers: producers,
			shared:    shared,
			want:      "unclassified runtime-surface writer internal/reducer/newfamily/writer.go",
		},
		"excluded builder gains a caller": {
			seed: func() {
				write("cmd/reducer/wiring.go", "package main\nvar _ = cypher.BuildCanonicalWorkloadInstanceUpsert\n")
			},
			producers: producers,
			shared:    shared,
			want:      "claims BuildCanonicalWorkloadInstanceUpsert has no production caller",
		},
		"producer dropped from the fence": {
			seed:      func() {},
			producers: nil,
			shared:    shared,
			want:      "producer domain workload_materialization of internal/reducer/workload/materializer_templates.go is not in runtimeProducerDomains",
		},
		"shared intent producer dropped from the fence": {
			seed:      func() {},
			producers: producers,
			shared:    nil,
			want:      "shared intent producer domain repo_dependency of internal/storage/cypher/canonical/node/relationships_edges.go is not in readiness.RuntimeSharedIntentProducerDomainNames",
		},
	}
	for name, tc := range cases {
		tc.seed()
		problems := runtimeProducerSetProblems(t, root, classes, tc.producers, tc.shared)
		if !slices.ContainsFunc(problems, func(p string) bool { return strings.Contains(p, tc.want) }) {
			t.Fatalf("%s: problems = %v, want one containing %q", name, problems, tc.want)
		}
	}
}
