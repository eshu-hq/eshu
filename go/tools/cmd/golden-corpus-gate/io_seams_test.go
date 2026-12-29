// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"strings"
	"testing"

	gg "github.com/eshu-hq/eshu/go/tools/internal/goldengate"
)

// fakeCounter satisfies graphCounter from maps keyed by identifier.
type fakeCounter struct {
	nodes map[string]int64
	edges map[string]int64
	corr  map[string]int64 // key "from|rel|to"
	// corrEv keys "from|rel|to|kind1,kind2" for evidence-filtered correlation
	// counts. A miss returns 0, modelling a shared edge that exists (corr > 0)
	// but carries no edge produced by the requested verb's evidence kind.
	corrEv map[string]int64
	// edgeProp keys "from|rel|to|kind1,kind2|prop" -> the property value of each
	// matching (evidence-narrowed) edge ("" = absent). nodeProp keys "label|prop".
	edgeProp map[string][]string
	nodeProp map[string][]string
	// selfLoop keys "label|relationship|property|value" -> self-loop edge count.
	selfLoop map[string]int64
	// elements is every node and edge with its property map.
	elements []gg.GraphElementProperties
	err      error
}

func (f fakeCounter) CountNodes(_ context.Context, label string) (int64, error) {
	return f.nodes[label], f.err
}

func (f fakeCounter) CountEdges(_ context.Context, rel string) (int64, error) {
	return f.edges[rel], f.err
}

func (f fakeCounter) CountCorrelation(_ context.Context, from, rel, to string) (int64, error) {
	return f.corr[from+"|"+rel+"|"+to], f.err
}

func (f fakeCounter) CountCorrelationWithEvidence(_ context.Context, from, rel, to string, kinds []string) (int64, error) {
	return f.corrEv[from+"|"+rel+"|"+to+"|"+strings.Join(kinds, ",")], f.err
}

func (f fakeCounter) ListCorrelationEdgeProperty(_ context.Context, from, rel, to string, kinds []string, prop string) ([]string, error) {
	return f.edgeProp[from+"|"+rel+"|"+to+"|"+strings.Join(kinds, ",")+"|"+prop], f.err
}

func (f fakeCounter) ListNodeProperty(_ context.Context, label, prop string) ([]string, error) {
	return f.nodeProp[label+"|"+prop], f.err
}

func (f fakeCounter) CountSelfLoopEdges(_ context.Context, label, relationship, property, value string) (int64, error) {
	return f.selfLoop[label+"|"+relationship+"|"+property+"|"+value], f.err
}

// dartSelfLoopFloor seeds the unconditionally-asserted required_self_loops
// exact bound (sl-dart-calls-recursion, issue #5349) so a minimal-gate test can
// satisfy the snapshot's required self-loops while focusing on its own
// assertion. The pinned count of 2 mirrors tests/fixtures/ecosystems/
// dart_comprehensive/calls.dart's recursionFib + recursionFact self-calls (see
// testdata/golden/e2e-20repo-snapshot.json).
// pinnedSelfLoopCounts seeds every unconditionally-asserted required_self_loops
// row (sl-dart-calls-recursion, sl-value-flow-cloud-sink #6785) for fakes whose
// intent is a different assertion family (required-only existence, advisory
// correlations) so a new required row does not re-target those tests.
func pinnedSelfLoopCounts() map[string]int64 {
	return map[string]int64{
		"Function|CALLS|language|dart":                    2,
		"Function|TAINT_FLOWS_TO|name|StoreUploadReceipt": 1,
	}
}

// fileLanguageFloor seeds every unconditionally-asserted required_nodes floor
// (rn-file-language, rn-dataplex-entry-group, rn-identity-platform-config,
// rn-flux-kustomization-source-ref, rn-flux-git-repository-url,
// rn-flux-oci-repository-url, rn-flux-bucket-name, rn-flux-helm-release-
// source-ref, rn-flux-helm-repository-url,
// rn-terraform-resource-attribute-promotion,
// rn-terraform-state-provider-binding, rn-codeowner-team-ref,
// rn-cloud-resource-running-image, rn-ec2-instance-identity-ami,
// rn-ec2-ami-node,
// rn-elixir-mix-declaration, rn-swift-tools-version-declaration,
// rn-dart-pubspec-declaration, rn-dart-fvmrc-declaration,
// rn-perl-cpanfile-declaration, rn-perl-version-declaration,
// rn-haskell-stack-declaration, rn-haskell-cabal-declaration,
// rn-crossplane-package-install-evidence-artifact,
// rn-crossplane-package-dependency-evidence-artifact) so a
// minimal-gate test can satisfy the snapshot's required nodes while focusing
// on its own assertion. The two GCP posture-only entries pin identity via a
// single CloudResource node carrying the matching resource_type value; the
// four Flux PR A entries (issue #5360 PR A) pin identity via a
// FluxKustomization node carrying source_ref_kind, a FluxGitRepository node
// carrying url, a FluxOCIRepository node carrying url, and a FluxBucket node
// carrying bucket_name; the two Flux Helm entries (issue #5483 C1) pin
// identity via a FluxHelmRelease node carrying source_ref_kind and a
// FluxHelmRepository node carrying url; the #5441 entry pins identity via a
// TerraformStateResource node (renamed from TerraformResource by #5443)
// carrying tf_attr_instance_type; the #5446 entry pins identity via the SAME
// TerraformStateResource node additionally carrying provider="aws";
// CodeownerTeam/ref (#5419 Phase 5); RuntimeDeclaration identity and spec
// properties (#8816); the #5450 entry pins identity via
// CloudResource nodes carrying running_image_ref and running_image_digest (the
// two ECS running tasks' and Lambda function's deployed image evidence); and the
// #5448 entry pins identity via a CloudResource node carrying ami_id (the EC2
// instance identity materialization's disjoint augment property); and the
// #5717 entry pins identity via a CloudResource node carrying resource_type
// aws_ec2_ami (the AMI node class that lets the #5448 relationship resolve);
// and the new AppSync API resource identity (whose lifecycle summary is
// asserted on cloud inventory readback); and the two Crossplane package
// entries (issues #12641, #12665) pin identity via EvidenceArtifact nodes
// carrying evidence_kind and matched_value;
// see testdata/golden/e2e-20repo-snapshot.json.
func fileLanguageFloor() (map[string]int64, map[string][]string) {
	langs := make([]string, 10)
	for i := range langs {
		langs[i] = "go"
	}
	nodes := map[string]int64{
		"File":                   int64(len(langs)),
		"DockerfileInstall":      3,
		"CloudResource":          3,
		"FluxKustomization":      1,
		"FluxGitRepository":      1,
		"FluxOCIRepository":      1,
		"FluxBucket":             1,
		"FluxHelmRelease":        1,
		"FluxHelmRepository":     1,
		"TerraformStateResource": 1,
		"CodeownerTeam":          1,
		"RuntimeDeclaration":     28,
		"PackageArtifact":        1,
		"RegistryEvent":          1,
		"EvidenceArtifact":       2,
	}
	nodeProp := map[string][]string{
		"File|language":                   langs,
		"EvidenceArtifact|evidence_kind":  {"CROSSPLANE_PACKAGE_INSTALL", "CROSSPLANE_PACKAGE_DEPENDENCY"},
		"EvidenceArtifact|matched_value":  {"acme/crossplane-config-base", "acme/crossplane-config-network"},
		"DockerfileInstall|name":          {"curl", "curl", "ca-certificates"},
		"DockerfileInstall|manager":       {"apt-get", "apt-get", "apt-get"},
		"DockerfileInstall|stage":         {"builder", "builder", "final"},
		"DockerfileInstall|category":      {"package", "package", "package"},
		"DockerfileInstall|relative_path": {"Dockerfile", "Dockerfile", "Dockerfile"},
		"DockerfileInstall|version":       {"8.2"},
		// rn-package-artifact-hashes (#5820 P2 review finding): mirrors the
		// package_registry supply-chain-demo cassette's
		// github.com/acme/lib-common@1.0.0 package_artifact fact hashes, "|"
		// joined the way boltPropertyString joins a live Bolt list property.
		"PackageArtifact|hashes": {
			"sha256:e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855|" +
				"sha512:cf83e1357eefb8bdf1542850d66d8007d620e4050b5715dc83f4a921d36ce9ce47d0d13c5d85f2b0ff8318d2877eec2f63b931bd47417a81a538327af927da3e",
		},
		// rn-registry-event-fields: mirrors the package_registry
		// supply-chain-demo cassette's github.com/acme/lib-common@1.0.0
		// registry_event fact's event_type (event_key serial:9988), the same
		// non-vacuity precedent as PackageArtifact|hashes above.
		"RegistryEvent|event_type": {"yank"},
		"CloudResource|resource_type": {
			"dataplex.googleapis.com/EntryGroup",
			"identitytoolkit.googleapis.com/Config",
			// rn-ec2-ami-node (#5717): the AMI's own aws_resource identity fact
			// materializes as an ordinary CloudResource node under this
			// resource_type via the generic AWS resource node materialization
			// path.
			"aws_ec2_ami",
			"aws_appsync_graphql_api",
			"aws_eks_cluster",
			"aws_eks_nodegroup",
			"aws_eks_addon",
		},
		"CloudResource|uid": {
			"ebb466e52cc949aa5efc8ce1cfa38014a98f9bb6b6f1be61a7e3e972f3b26d67",
			"f21d65a5c93f368bb92a20b32ba2fd51c9c2210a00e51dac5ce9e77462b13727",
			"1c239aaba3f3c257b7cc8fa06530cf38bf04b810a3b1f546bb4a2efbbb2e2cc5",
		},
		"CloudResource|resource_id": {
			"arn:aws:eks:us-east-1:123456789012:cluster/demo-cluster",
			"arn:aws:eks:us-east-1:123456789012:nodegroup/demo-cluster/demo-nodes/0000000000000000000000000000000a",
			"arn:aws:eks:us-east-1:123456789012:addon/demo-cluster/vpc-cni/0000000000000000000000000000000b",
		},
		"CloudResource|ami_id":                         {"ami-000000000000000a"},
		"FluxKustomization|source_ref_kind":            {"GitRepository"},
		"FluxGitRepository|url":                        {"https://github.com/acme/flux-system"},
		"FluxOCIRepository|url":                        {"oci://ghcr.io/acme/app-manifests"},
		"FluxBucket|bucket_name":                       {"flux-artifacts"},
		"FluxHelmRelease|source_ref_kind":              {"HelmRepository"},
		"FluxHelmRepository|url":                       {"https://stefanprodan.github.io/podinfo"},
		"TerraformStateResource|tf_attr_instance_type": {"t3.micro"},
		"TerraformStateResource|provider":              {"aws"},
		"CodeownerTeam|ref":                            {"@eshu-hq/platform"},
		"RuntimeDeclaration|repo_id":                   {"repository:r_go", "repository:r_php", "repository:r_python", "repository:r_ruby", "repository:r_ruby", "repository:r_jvm", "repository:r_jvm", "repository:r_jvm", "repository:r_jvm", "repository:r_jvm", "repository:r_go", "repository:r_go", "repository:r_go", "repository:r_iac", "repository:r_iac", "repository:r_iac", "repository:r_iac", "repository:r_rust", "repository:r_node", "repository:r_node", "repository:r_elixir", "repository:r_swift", "repository:r_dart", "repository:r_dart", "repository:r_perl", "repository:r_perl", "repository:r_haskell", "repository:r_haskell"},
		"RuntimeDeclaration|relative_path":             {".tool-versions", "composer.json", "runtime_sources/runtime.txt", "runtime-declarations/Gemfile", "runtime-declarations/Gemfile.lock", "runtime_jvm/pom.xml", "runtime_jvm/build.gradle", "runtime_jvm/build.gradle.kts", "runtime_jvm/build.sbt", "runtime_jvm/project/build.properties", "runtime-declarations/dotnet/global.json", "runtime-declarations/dotnet/App.csproj", "runtime-declarations/dotnet/App.csproj", "runtime_iac/main.tf", "runtime_iac/terragrunt.hcl", "runtime_iac/.terragrunt-version", "runtime_iac/charts/app/Chart.yaml", "runtime_rust/Cargo.toml", "runtime_node/bun/package.json", "runtime_node/deno/package.json", "runtime_elixir/mix.exs", "runtime_swift/Package.swift", "runtime_dart/pubspec.yaml", "runtime_dart/.fvmrc", "runtime_perl/cpanfile", "runtime_perl/.perl-version", "runtime_haskell_stack/stack.yaml", "runtime_haskell_cabal/demo.cabal"},
		"RuntimeDeclaration|line_number":               {"1", "6", "1", "2", "10", "4", "1", "1", "1", "1", "3", "3", "3", "2", "1", "1", "4", "4", "1", "1", "8", "1", "3", "1", "1", "1", "3", "1"},
		"RuntimeDeclaration|runtime":                   {"go", "php", "python", "ruby", "ruby", "java", "java", "java", "scala", "sbt", "dotnet", "dotnet", "dotnet", "terraform", "terraform", "terragrunt", "kubernetes", "rust", "bun", "deno", "elixir", "swift", "dart", "dart", "perl", "perl", "haskell", "haskell"},
		"RuntimeDeclaration|source_kind":               {"tool_versions", "composer_json_require_php", "runtime_txt", "gemfile_ruby", "gemfile_lock_ruby_version", "pom_maven_compiler_release", "gradle_java_toolchain", "gradle_kotlin_jvm_toolchain", "sbt_scala_version", "sbt_build_properties_version", "dotnet_global_json_sdk", "dotnet_csproj_target_frameworks", "dotnet_csproj_target_frameworks", "terraform_required_version", "terragrunt_version_constraint", "terragrunt_version", "helm_chart_kube_version", "cargo_package_rust_version", "package_json_package_manager", "package_json_package_manager", "mix_exs_elixir", "swift_tools_version", "dart_pubspec_environment_sdk", "dart_fvmrc_flutter", "cpanfile_perl", "perl_version", "stack_yaml_resolver", "cabal_tested_with"},
		"RuntimeDeclaration|order_index":               {"0", "0", "0", "0", "0", "0", "0", "0", "0", "0", "0", "0", "1", "0", "0", "0", "0", "0", "0", "0", "0", "0", "0", "0", "0", "0", "0", "0"},
		"RuntimeDeclaration|raw_spec":                  {"1.22.5", ">=8.1", "python-3.11.2", ">= 3.2, < 4.0", "ruby 3.3.1p55", "21", "21", "21", "3.3.1", "1.9.9", "8.0.300", "net8.0", "net9.0", ">= 1.6.0", "~> 1.6", "0.58.0", ">= 1.27.0", "1.78.0", "1.1.0", "2.0.0", "~> 1.17", "5.9", ">=3.0.0 <4.0.0", "3.22.0", "5.38.0", "5.38.2", "lts-22.43", "GHC==9.4.8"},
		"RuntimeDeclaration|spec_kind":                 {"exact", "range", "exact", "range", "exact", "partial", "partial", "partial", "exact", "exact", "exact", "alias", "alias", "range", "range", "exact", "range", "exact", "exact", "exact", "range", "partial", "range", "exact", "exact", "exact", "alias", "alias"},
		"CloudResource|running_image_ref": {
			"123456789012.dkr.ecr.us-east-1.amazonaws.com/supply-chain-demo:latest",
			"123456789012.dkr.ecr.us-east-1.amazonaws.com/supply-chain-demo:latest",
			"123456789012.dkr.ecr.us-east-1.amazonaws.com/deployable-source:latest",
		},
		// running_image_digest carries the BARE digest for both ECS and Lambda
		// (issue #5450 P2 fix): the full registry/repository@digest reference
		// is available via running_image_ref, and running_image_digest is
		// normalized to "sha256:<hex>" for both resource types so a consumer
		// never has to branch on resource_type to know which shape it is
		// getting.
		"CloudResource|running_image_digest": {
			"sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
			// #5452: the ECS running task now runs the SCANNED vulnerable digest
			// (...901a), so its supply_chain_impact finding classifies
			// runtime_confirmed via the query-time CloudResource probe.
			"sha256:abcdef1234567890abcdef1234567890abcdef1234567890abcdef1234567890",
			"sha256:0000000000000000000000000000000000000000000000000000000000aaaacc",
		},
	}
	return nodes, nodeProp
}

func TestCheckGraphRequiredOnlyPassesOnExistence(t *testing.T) {
	snap, err := LoadSnapshot(goldenSnapshotPath())
	if err != nil {
		t.Fatal(err)
	}
	nodes, nodeProp := fileLanguageFloor()
	c := fakeCounter{
		corr: map[string]int64{
			"Repository|CORRELATES_DEPLOYABLE_UNIT|Repository": 2,
			"Function|RUNS_IN|Workload":                        1,
			"Repository|DEPENDS_ON|Repository":                 7,
			"KubernetesWorkload|RUNS_IMAGE|OciImageManifest":   1,
		},
		nodes:    nodes,
		nodeProp: nodeProp,
		selfLoop: pinnedSelfLoopCounts(),
	}
	var r Report
	if err := checkGraph(context.Background(), c, snap, true, map[string]bool{"rc-1": true, "rc-3": true}, nil, &r); err != nil {
		t.Fatalf("checkGraph err = %v", err)
	}
	if r.Failed() {
		t.Fatalf("expected pass; findings: %+v", r.Findings)
	}
}

func TestCheckGraphAdvisoryCorrelationDoesNotBlock(t *testing.T) {
	snap, err := LoadSnapshot(goldenSnapshotPath())
	if err != nil {
		t.Fatal(err)
	}
	// rc-1 and rc-3 present; rc-2 and rc-4 absent but advisory (not in blocking set).
	nodes, nodeProp := fileLanguageFloor()
	c := fakeCounter{
		corr: map[string]int64{
			"Repository|CORRELATES_DEPLOYABLE_UNIT|Repository": 1,
			"Repository|DEPENDS_ON|Repository":                 1,
		},
		nodes:    nodes,
		nodeProp: nodeProp,
		selfLoop: pinnedSelfLoopCounts(),
	}
	var r Report
	if err := checkGraph(context.Background(), c, snap, true, map[string]bool{"rc-1": true, "rc-3": true}, nil, &r); err != nil {
		t.Fatalf("checkGraph err = %v", err)
	}
	if r.Failed() {
		t.Fatalf("advisory rc-2/rc-4 absence must not fail the minimal gate; findings: %+v", r.Findings)
	}
}

func TestCheckGraphRequiredFailsWhenCorrelationMissing(t *testing.T) {
	snap, err := LoadSnapshot(goldenSnapshotPath())
	if err != nil {
		t.Fatal(err)
	}
	var r Report
	if err := checkGraph(context.Background(), fakeCounter{}, snap, true, map[string]bool{"rc-1": true, "rc-3": true}, nil, &r); err != nil {
		t.Fatalf("checkGraph err = %v", err)
	}
	if !r.Failed() {
		t.Fatal("expected failure when blocking correlations are absent")
	}
}

func TestSplitCSVTrimsAndDropsEmpty(t *testing.T) {
	got := splitCSV("rc-1, rc-3 ,, code_calls")
	want := []string{"rc-1", "rc-3", "code_calls"}
	if len(got) != len(want) {
		t.Fatalf("splitCSV = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("splitCSV[%d] = %q, want %q", i, got[i], want[i])
		}
	}
	if len(splitCSV("")) != 0 || len(splitCSV("  ,  ")) != 0 {
		t.Error("empty / whitespace-only input must yield no elements")
	}
}

func TestPhaseSet(t *testing.T) {
	s, err := phaseSet("all")
	if err != nil || !s["drains"] || !s["graph"] || !s["query"] || !s["timing"] {
		t.Errorf("all => %+v, err=%v", s, err)
	}
	s, err = phaseSet("drains,graph")
	if err != nil || !s["drains"] || !s["graph"] || s["query"] || s["timing"] {
		t.Errorf("subset => %+v, err=%v", s, err)
	}
	for _, retired := range []string{"statement-coverage", "writer-coverage", "bogus"} {
		if _, err := phaseSet(retired); err == nil {
			t.Errorf("phaseSet(%q) = nil error, want unknown phase error", retired)
		}
	}
}
