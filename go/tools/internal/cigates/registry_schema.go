// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cigates

// YAML-only registry shapes stay separate from the public gate model so
// registry.go remains focused on the runtime contract and load validation.
type registryFile struct {
	Version              string                    `yaml:"version"`
	Gates                []gateFile                `yaml:"gates"`
	GateFragments        []string                  `yaml:"gate_fragments"`
	HygieneHooks         []hygieneHookFile         `yaml:"hygiene_hooks"`
	NonGateWorkflows     []nonGateWorkflowFile     `yaml:"non_gate_workflows"`
	RequiredStatusChecks []requiredStatusCheckFile `yaml:"required_status_checks"`
	MergeGroupSlimGates  []string                  `yaml:"merge_group_slim_gates"`
}

type gateFile struct {
	ID               string            `yaml:"id"`
	Name             string            `yaml:"name"`
	Category         string            `yaml:"category"`
	Layer            string            `yaml:"layer"`
	Purpose          string            `yaml:"purpose"`
	Tier             string            `yaml:"tier"`
	Blocking         bool              `yaml:"blocking"`
	Triggers         []string          `yaml:"triggers"`
	SelfTestTriggers *[]string         `yaml:"self_test_triggers"`
	GeneratorInputs  []string          `yaml:"generator_inputs"`
	Local            *localFile        `yaml:"local"`
	CI               ciFile            `yaml:"ci"`
	Requirements     []string          `yaml:"requirements"`
	CIOnlyReason     string            `yaml:"ci_only_reason"`
	LocalOnlyReason  string            `yaml:"local_only_reason"`
	HookID           string            `yaml:"hook_id"`
	Regenerate       map[string]string `yaml:"regenerate"`
	Disabled         *disabledFile     `yaml:"disabled"`
}

type localFile struct {
	Command       string `yaml:"command"`
	TestCommand   string `yaml:"test_command"`
	PrePush       string `yaml:"pre_push"`
	PrePushReason string `yaml:"pre_push_reason"`
}

type ciFile struct {
	Workflow   string   `yaml:"workflow"`
	Job        string   `yaml:"job"`
	CheckNames []string `yaml:"check_names"`
}

type hygieneHookFile struct {
	ID     string `yaml:"id"`
	Reason string `yaml:"reason"`
}

type nonGateWorkflowFile struct {
	File   string `yaml:"file"`
	Reason string `yaml:"reason"`
}

type requiredStatusCheckFile struct {
	Context                 string `yaml:"context"`
	Workflow                string `yaml:"workflow"`
	Job                     string `yaml:"job"`
	SourceWorkflow          string `yaml:"source_workflow"`
	External                bool   `yaml:"external,omitempty"`
	IntegrationID           *int64 `yaml:"integration_id,omitempty"`
	AggregatesBlockingGates bool   `yaml:"aggregates_blocking_gates"`
	// RulesetRequired is a pointer so an omitted key is distinguishable from an
	// explicit false; Load maps omitted to true.
	RulesetRequired *bool `yaml:"ruleset_required"`
}
