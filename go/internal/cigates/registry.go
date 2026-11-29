// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cigates

import (
	"fmt"
	"sort"
	"strings"
)

// Tier is the ordered stage at which a gate runs.
// Ordering: pre-commit < pre-push < pre-pr < ci-heavy < manual.
type Tier string

const (
	// TierPreCommit runs at git commit time (fast structural checks).
	TierPreCommit Tier = "pre-commit"
	// TierPrePush runs at git push time (slightly heavier checks).
	TierPrePush Tier = "pre-push"
	// TierPrePR runs before a pull request is opened (full local suite).
	TierPrePR Tier = "pre-pr"
	// TierCIHeavy runs only in CI (requires services, long wall time).
	TierCIHeavy Tier = "ci-heavy"
	// TierManual runs on demand only.
	TierManual Tier = "manual"
)

// tierOrder maps each Tier to a numeric rank for comparisons.
var tierOrder = map[Tier]int{
	TierPreCommit: 1,
	TierPrePush:   2,
	TierPrePR:     3,
	TierCIHeavy:   4,
	TierManual:    5,
}

// TierAtMost reports whether t is at most other in the ordering.
// Returns false for unknown tiers.
func TierAtMost(t, other Tier) bool {
	a, aOK := tierOrder[t]
	b, bOK := tierOrder[other]
	return aOK && bOK && a <= b
}

// Category classifies a gate's concern.
type Category string

const (
	// CategoryExactness gates that verify contract drift (OpenAPI, route coverage, …).
	CategoryExactness Category = "exactness"
	// CategoryRace gates that run the Go race detector.
	CategoryRace Category = "race"
	// CategorySecurity security-scanner gates.
	CategorySecurity Category = "security"
	// CategoryDocs documentation build gates.
	CategoryDocs Category = "docs"
	// CategoryFrontend JavaScript/TypeScript gates.
	CategoryFrontend Category = "frontend"
	// CategoryBuild compilation and build gates.
	CategoryBuild Category = "build"
	// CategoryTelemetry observability coverage gates.
	CategoryTelemetry Category = "telemetry"
	// CategoryHygiene style, formatting, and structural hygiene gates.
	CategoryHygiene Category = "hygiene"
	// CategoryRelease release and publish gates.
	CategoryRelease Category = "release"
)

// Requirement names a tool or service a gate needs to run.
type Requirement string

const (
	// ReqGo requires the Go toolchain.
	ReqGo Requirement = "go"
	// ReqNode requires Node.js.
	ReqNode Requirement = "node"
	// ReqDocker requires Docker.
	ReqDocker Requirement = "docker"
	// ReqNornicDB requires a running NornicDB instance.
	ReqNornicDB Requirement = "nornicdb"
	// ReqPostgres requires a running Postgres instance.
	ReqPostgres Requirement = "postgres"
	// ReqNetwork requires external network access.
	ReqNetwork Requirement = "network"
	// ReqCredentials requires deployment credentials.
	ReqCredentials Requirement = "credentials"
	// ReqReleaseToken requires a release token.
	ReqReleaseToken Requirement = "release_token"
)

// Local holds the local execution config for a gate.
type Local struct {
	// Command is the shell command to run the gate locally.
	Command string
	// TestCommand is the optional self-test mirror run after Command locally.
	TestCommand string
	// PrePushDeferred is true when this gate is deferred out of the fast
	// `ci-gates run --pre-push` selection lane (`scripts/dev/pre-push.sh`,
	// the floor run before every push). It still runs via `make pre-pr` /
	// `make pre-pr-full` and in CI when its paths change: deferring moves a gate's
	// enforcement to CI, it never removes it. See PrePushReason.
	PrePushDeferred bool
	// PrePushFloor is true when this gate is registered `local.pre_push:
	// floor`. Under `--pre-push` only floor gates run; every other triggered
	// gate is deferred to `make pre-pr` and CI with a printed DEFER-CI line.
	PrePushFloor bool
	// PrePushReason explains why this gate is deferred from `--pre-push`,
	// normally citing the measured cost. Required when PrePushDeferred is
	// true; empty otherwise.
	PrePushReason string
}

// CI holds the CI execution config for a gate.
type CI struct {
	// Workflow is the GitHub Actions workflow filename under .github/workflows/.
	Workflow string
	// Job is the display name of the CI job.
	Job string
	// CheckNames lists the concrete API-visible check names for a matrix job.
	// It is empty when Job itself is the concrete check name.
	CheckNames []string
}

// RequiredStatusCheck is a GitHub ruleset status context declared by the
// repository. At most one entry aggregates all path-selected blocking gates.
type RequiredStatusCheck struct {
	// Context is the status-check context configured in the GitHub ruleset.
	Context string
	// Workflow is the GitHub Actions workflow filename that reports Context.
	// Must be empty when External is true.
	Workflow string
	// Job is the workflow job that reports or publishes Context.
	// Must be empty when External is true.
	Job string
	// SourceWorkflow is the trusted workflow_run source that wakes an aggregate
	// publisher. It is empty for directly required workflow jobs and external checks.
	SourceWorkflow string
	// External marks a required status reported outside GitHub Actions workflows
	// (for example, an external reviewer daemon such as reviewd).
	External bool
	// IntegrationID pins the GitHub App allowed to report Context, or nil when
	// External is true and any authorized PAT/reporter may post Context.
	IntegrationID *int64
	// AggregatesBlockingGates marks the required context that waits for every
	// path-selected gate whose Blocking field is true. It is optional: a
	// manifest with no aggregator enforces its ruleset-required contexts
	// directly, and at most one aggregator may be declared.
	AggregatesBlockingGates bool
	// RulesetRequired reports whether the live GitHub ruleset lists Context as
	// a required status check. Load defaults it to true when the registry omits
	// ruleset_required. A false entry stays in the manifest for the publisher
	// contract but is excluded from the live-ruleset comparison
	// (ci-gates contexts --ruleset-only).
	RulesetRequired bool
}

// Gate is a single CI/local gate entry in the registry.
type Gate struct {
	// ID is the stable kebab-case identifier, unique within the registry.
	ID string
	// Name is the human-readable display name.
	Name string
	// Category classifies the gate's concern.
	Category Category
	// Layer is the testing layer the gate belongs to (see registry_layer.go).
	// Descriptive only; empty when the registry row does not declare one.
	Layer Layer
	// Purpose is one plain sentence saying what the gate checks.
	Purpose string
	// Tier is the ordered stage at which this gate runs.
	Tier Tier
	// Blocking controls whether a gate failure is required (true) or advisory (false).
	Blocking bool
	// Triggers are the path globs that activate this gate when matched against changed paths.
	// Must be non-empty.
	Triggers []string
	// SelfTestTriggers narrows a distinct local.test_command. Nil always runs it.
	// Every declared entry must also appear in Triggers.
	SelfTestTriggers []string
	// GeneratorInputs names the file classes whose changes can alter this
	// gate's regenerated output (#9621). Every entry must be matched by at
	// least one of Triggers (checked by the registry drift check), so a PR
	// changing a generator input always selects this gate. Gates with a
	// non-empty Regenerate map must declare this; other gates may declare
	// it to gain the same selection proof.
	GeneratorInputs []string
	// Local is the local execution config. Nil when the gate is CI-only.
	Local *Local
	// CI is the CI execution config.
	CI CI
	// Requirements lists the tools or services this gate needs.
	Requirements []Requirement
	// CIOnlyReason is required and non-empty when Local is nil; it explains why
	// the gate cannot run locally.
	CIOnlyReason string
	// LocalOnlyReason is required and non-empty when CI.Workflow is blank but
	// Local is set; it explains why the gate has no CI workflow equivalent.
	LocalOnlyReason string
	// HookID is the .pre-commit-config.yaml hook id that this gate corresponds to.
	// Empty when the gate has no direct local hook equivalent.
	HookID string
	// Regenerate maps a generated path this gate owns to the shell command
	// that regenerates it. scripts/dev/regen-conflicts.sh reads the same map
	// from the YAML to resolve rebase conflicts on generated files without
	// hand-editing them. Keys may carry shell glob metacharacters (the
	// readiness inventory's per-package modules); the helper matches them
	// with shell case patterns. Commands must need no YAML double-quote
	// escapes (no embedded double quotes or backslashes): the helper parses
	// the raw fragment text, so an escape would read differently there than
	// the decoded value here. Empty when the gate owns no generated file.
	Regenerate map[string]string
	// Disabled is non-nil when an owner order switched this gate off. See the
	// Disabled type; nil for every ordinary row.
	Disabled *Disabled
}

// HygieneHook declares a .pre-commit-config.yaml local hook id that is
// intentional basic hygiene and deliberately NOT a registry gate.
type HygieneHook struct {
	// ID is the pre-commit hook id.
	ID string
	// Reason explains why this hook is hygiene rather than a gate.
	Reason string
}

// NonGateWorkflow declares a .github/workflows/*.yml filename that is
// intentionally not a PR gate (e.g. a deploy, release, schedule, or bot workflow).
type NonGateWorkflow struct {
	// File is the workflow filename (basename only, e.g. "deploy-root-docs.yml").
	File string
	// Reason explains why this workflow is not a PR gate.
	Reason string
}

// Registry is the parsed ci-gates registry.
type Registry struct {
	// Version is the registry schema version.
	Version string
	// Gates is the ordered list of gate entries.
	Gates []Gate
	// HygieneHooks lists pre-commit hook ids that are basic hygiene and
	// intentionally not registry gates.
	HygieneHooks []HygieneHook
	// NonGateWorkflows lists .github/workflows/*.yml files that are not PR gates.
	NonGateWorkflows []NonGateWorkflow
	// RequiredStatusChecks is the repository-owned manifest of status contexts
	// configured as required by the live GitHub ruleset.
	RequiredStatusChecks []RequiredStatusCheck
	gateFragments        []string
	// mergeGroupSlim is the owner-fixed ordered set of gate IDs the
	// merge_group lane selects (#7859 P3). It replaces changed-path matching
	// on the merge_group event only; pull-request selection never reads it.
	mergeGroupSlim []string
}

// MergeGroupSlim returns the owner-fixed ordered set of gate IDs the
// merge_group lane selects, in registry order. The returned slice does not
// alias Registry.
func (r *Registry) MergeGroupSlim() []string {
	return append([]string(nil), r.mergeGroupSlim...)
}

// validCategories is the closed set of allowed Category values.
var validCategories = map[Category]struct{}{
	CategoryExactness: {},
	CategoryRace:      {},
	CategorySecurity:  {},
	CategoryDocs:      {},
	CategoryFrontend:  {},
	CategoryBuild:     {},
	CategoryTelemetry: {},
	CategoryHygiene:   {},
	CategoryRelease:   {},
}

// KnownCategory reports whether c is one of the registry's enumerated categories.
// Callers that accept a category filter from the command line use this to reject
// a typo (e.g. "exactnes") rather than silently unselecting every gate.
func KnownCategory(c Category) bool {
	_, ok := validCategories[c]
	return ok
}

// CategoryNames returns the enumerated category values in a stable, sorted order
// for use in error messages.
func CategoryNames() []string {
	names := make([]string, 0, len(validCategories))
	for c := range validCategories {
		names = append(names, string(c))
	}
	sort.Strings(names)
	return names
}

// validRequirements is the closed set of allowed Requirement values.
var validRequirements = map[Requirement]struct{}{
	ReqGo:           {},
	ReqNode:         {},
	ReqDocker:       {},
	ReqNornicDB:     {},
	ReqPostgres:     {},
	ReqNetwork:      {},
	ReqCredentials:  {},
	ReqReleaseToken: {},
}

// trimRegenerateMap copies a gate file's regenerate: map with surrounding
// whitespace trimmed, so Load stores the canonical form Validate checks.
func trimRegenerateMap(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for regenPath, regenCommand := range in {
		out[strings.TrimSpace(regenPath)] = strings.TrimSpace(regenCommand)
	}
	return out
}

// Load reads and structurally validates the ci-gates registry at path.
// Validation checks: unique IDs, non-empty triggers with no duplicate entry
// within one gate's own triggers: list, valid category/tier/requirement
// enum values, that local==null gates have a non-empty ci_only_reason, and
// that a blocking:false gate with no CI backstop (ci.workflow and ci.job
// both empty) has a non-empty local_only_reason.
func Load(path string) (*Registry, error) {
	parsed, err := decodeRegistryFile(path)
	if err != nil {
		return nil, err
	}

	reg := &Registry{Version: parsed.Version, gateFragments: append([]string(nil), parsed.GateFragments...)}
	seenIDs := make(map[string]struct{}, len(parsed.Gates))

	for i, gf := range parsed.Gates {
		id := strings.TrimSpace(gf.ID)
		if id == "" {
			return nil, fmt.Errorf("ci-gates registry %s: gate[%d] has blank id", path, i)
		}
		if _, dup := seenIDs[id]; dup {
			return nil, fmt.Errorf("ci-gates registry %s: gate id %q is not unique", path, id)
		}
		seenIDs[id] = struct{}{}

		cat := Category(strings.TrimSpace(gf.Category))
		if _, ok := validCategories[cat]; !ok {
			return nil, fmt.Errorf("ci-gates registry %s: gate %q has invalid category %q", path, id, gf.Category)
		}

		layer, err := parseLayer(path, id, gf.Layer)
		if err != nil {
			return nil, err
		}

		// Tier is required: the smoke tier (#8617 step 5) and every
		// stage comparison depend on it, and an empty tier must not be
		// read as "fastest" by a consumer that skips the membership
		// check. Missing and unknown values fail identically.
		tier := Tier(strings.TrimSpace(gf.Tier))
		if _, ok := tierOrder[tier]; !ok {
			return nil, fmt.Errorf("ci-gates registry %s: gate %q has invalid tier %q (tier is required)", path, id, gf.Tier)
		}

		if len(gf.Triggers) == 0 {
			return nil, fmt.Errorf("ci-gates registry %s: gate %q has empty triggers (must be non-empty)", path, id)
		}
		seenTriggers, err := checkDuplicateTriggers(path, id, gf.Triggers)
		if err != nil {
			return nil, err
		}

		selfTestTriggers, err := parseSelfTestTriggers(path, id, gf.SelfTestTriggers, seenTriggers)
		if err != nil {
			return nil, err
		}

		generatorInputs, err := parseGeneratorInputs(path, id, gf.GeneratorInputs)
		if err != nil {
			return nil, err
		}

		reqs := make([]Requirement, 0, len(gf.Requirements))
		for _, r := range gf.Requirements {
			req := Requirement(strings.TrimSpace(r))
			if _, ok := validRequirements[req]; !ok {
				return nil, fmt.Errorf("ci-gates registry %s: gate %q has invalid requirement %q", path, id, r)
			}
			reqs = append(reqs, req)
		}

		var local *Local
		if gf.Local != nil {
			prePushDeferred, prePushFloor, prePushReason, err := parsePrePush(path, id, gf)
			if err != nil {
				return nil, err
			}
			local = &Local{
				Command:         strings.TrimSpace(gf.Local.Command),
				TestCommand:     strings.TrimSpace(gf.Local.TestCommand),
				PrePushDeferred: prePushDeferred,
				PrePushFloor:    prePushFloor,
				PrePushReason:   prePushReason,
			}
		}

		ciOnlyReason, localOnlyReason, err := validateLocalAndCIBackstop(path, id, gf, local, selfTestTriggers)
		if err != nil {
			return nil, err
		}

		disabled, err := parseDisabled(path, id, gf.Disabled, tier, gf.Blocking)
		if err != nil {
			return nil, err
		}

		reg.Gates = append(reg.Gates, Gate{
			ID:               id,
			Name:             strings.TrimSpace(gf.Name),
			Category:         cat,
			Layer:            layer,
			Purpose:          strings.TrimSpace(gf.Purpose),
			Tier:             tier,
			Blocking:         gf.Blocking,
			Triggers:         gf.Triggers,
			SelfTestTriggers: selfTestTriggers,
			GeneratorInputs:  generatorInputs,
			Local:            local,
			CI: CI{
				Workflow:   strings.TrimSpace(gf.CI.Workflow),
				Job:        strings.TrimSpace(gf.CI.Job),
				CheckNames: trimNonEmpty(gf.CI.CheckNames),
			},
			Requirements:    reqs,
			CIOnlyReason:    ciOnlyReason,
			LocalOnlyReason: localOnlyReason,
			HookID:          strings.TrimSpace(gf.HookID),
			Regenerate:      trimRegenerateMap(gf.Regenerate),
			Disabled:        disabled,
		})
	}

	if err := loadSideLists(path, parsed, reg); err != nil {
		return nil, err
	}

	if err := parseMergeGroupSlim(path, parsed.MergeGroupSlimGates, seenIDs, reg); err != nil {
		return nil, err
	}

	for i, rf := range parsed.RequiredStatusChecks {
		context := strings.TrimSpace(rf.Context)
		if context == "" {
			return nil, fmt.Errorf("ci-gates registry %s: required_status_checks[%d] has blank context", path, i)
		}
		var integrationID *int64
		if rf.IntegrationID != nil {
			v := *rf.IntegrationID
			integrationID = &v
		}
		rulesetRequired := rf.RulesetRequired == nil || *rf.RulesetRequired
		reg.RequiredStatusChecks = append(reg.RequiredStatusChecks, RequiredStatusCheck{
			Context:                 context,
			Workflow:                strings.TrimSpace(rf.Workflow),
			Job:                     strings.TrimSpace(rf.Job),
			SourceWorkflow:          strings.TrimSpace(rf.SourceWorkflow),
			External:                rf.External,
			IntegrationID:           integrationID,
			AggregatesBlockingGates: rf.AggregatesBlockingGates,
			RulesetRequired:         rulesetRequired,
		})
	}

	return reg, nil
}

func trimNonEmpty(values []string) []string {
	trimmed := make([]string, 0, len(values))
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			trimmed = append(trimmed, value)
		}
	}
	return trimmed
}
