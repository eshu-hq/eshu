// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workflowimage

import (
	"io"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

const (
	// EvidenceClassDeployTarget means a workflow command named exactly one
	// static deploy target after resolving literal workflow/job/step env.
	EvidenceClassDeployTarget = "workflow_deploy_target"
	// EvidenceClassDeployTargetUnresolved means a deploy command was found but
	// its target was dynamic, missing, or not a valid target identifier.
	EvidenceClassDeployTargetUnresolved = "workflow_deploy_target_unresolved"

	// CommandKindLambdaUpdateFunctionCode is `aws lambda update-function-code`.
	CommandKindLambdaUpdateFunctionCode = "aws_lambda_update_function_code"
	// DeployTargetKindLambdaFunction names an AWS Lambda function target.
	DeployTargetKindLambdaFunction = "aws_lambda_function"
)

// Reasons recorded on unresolved deploy-target evidence.
const (
	DeployTargetReasonFunctionNameMissing = "function_name_missing"
	DeployTargetReasonFunctionNameDynamic = "function_name_unresolved_expression"
	DeployTargetReasonFunctionNameInvalid = "function_name_not_a_lambda_identifier"
)

// DeployTarget is one public-safe workflow deploy-target evidence row. It
// never carries raw shell text: only the resolved target identity, the
// workflow location, and the classification.
type DeployTarget struct {
	WorkflowPath string
	JobName      string
	StepName     string
	// Line is the 1-based line of the step's `run:` key in the workflow file.
	Line        int
	CommandKind string
	TargetKind  string
	// TargetName is the resolved Lambda function name; empty when unresolved.
	TargetName string
	// TargetAccountID and TargetRegion are set only when the command named a
	// full or partial function ARN (account) or a static --region literal.
	TargetAccountID string
	TargetRegion    string
	EvidenceClass   string
	Reason          string
}

var (
	lambdaFunctionNamePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	lambdaFunctionARNPattern  = regexp.MustCompile(`^arn:aws[a-zA-Z-]*:lambda:([a-z0-9-]+):([0-9]{12}):function:([A-Za-z0-9_-]{1,64})$`)
	lambdaPartialARNPattern   = regexp.MustCompile(`^([0-9]{12}):function:([A-Za-z0-9_-]{1,64})$`)
	awsRegionPattern          = regexp.MustCompile(`^[a-z]{2}(-[a-z]+)+-[0-9]$`)
)

// ExtractGitHubActionsDeployTargets returns `aws lambda update-function-code`
// deploy-target evidence from GitHub Actions workflow YAML. Shell variables and
// `${{ env.NAME }}` expressions resolve only against static literal
// workflow/job/step `env:` bindings; any other expression, command
// substitution, script-local reassignment, or $GITHUB_ENV rebinding leaves
// the target unresolved so no false deploy edge can be derived from it.
func ExtractGitHubActionsDeployTargets(workflowPath string, content string) []DeployTarget {
	decoder := yaml.NewDecoder(strings.NewReader(content))
	var out []DeployTarget
	for {
		var document yaml.Node
		if err := decoder.Decode(&document); err != nil {
			if err == io.EOF {
				break
			}
			return nil
		}
		root := &document
		if root.Kind == yaml.DocumentNode && len(root.Content) > 0 {
			root = root.Content[0]
		}
		if root.Kind != yaml.MappingNode {
			continue
		}
		out = append(out, deployTargetsFromWorkflow(workflowPath, root)...)
	}
	return dedupeDeployTargets(out)
}

func deployTargetsFromWorkflow(workflowPath string, root *yaml.Node) []DeployTarget {
	workflowEnv := newEnvScope(nil, yamlMapValue(root, "env"))
	jobs := yamlMapValue(root, "jobs")
	if jobs == nil || jobs.Kind != yaml.MappingNode {
		return nil
	}
	var out []DeployTarget
	for i := 0; i+1 < len(jobs.Content); i += 2 {
		jobName := strings.TrimSpace(jobs.Content[i].Value)
		job := jobs.Content[i+1]
		if job.Kind != yaml.MappingNode {
			continue
		}
		jobEnv := newEnvScope(workflowEnv, yamlMapValue(job, "env"))
		steps := yamlMapValue(job, "steps")
		if steps == nil || steps.Kind != yaml.SequenceNode {
			continue
		}
		// priorScripts collects run scripts of earlier steps in this job; a
		// later step's variable may have been rebound through $GITHUB_ENV.
		var priorScripts []string
		for _, step := range steps.Content {
			if step.Kind != yaml.MappingNode {
				continue
			}
			runKey, runValue := yamlMapEntry(step, "run")
			if runValue == nil || runValue.Kind != yaml.ScalarNode {
				continue
			}
			script := runValue.Value
			stepEnv := newEnvScope(jobEnv, yamlMapValue(step, "env"))
			resolver := deployTargetResolver{
				env:          stepEnv,
				script:       script,
				priorScripts: priorScripts,
			}
			base := DeployTarget{
				WorkflowPath: workflowPath,
				JobName:      jobName,
				StepName:     strings.TrimSpace(scalarValue(yamlMapValue(step, "name"))),
				Line:         runKey.Line,
				CommandKind:  CommandKindLambdaUpdateFunctionCode,
				TargetKind:   DeployTargetKindLambdaFunction,
			}
			out = append(out, resolver.lambdaUpdateTargets(base)...)
			priorScripts = append(priorScripts, script)
		}
	}
	return out
}

// envScope is one static `env:` layer. A layer whose `env:` is not a plain
// mapping (for example a `${{ fromJSON(...) }}` expression) is opaque: any
// name could be bound there, so lookups that reach it fail closed.
type envScope struct {
	parent *envScope
	values map[string]envValue
	opaque bool
}

type envValue struct {
	value  string
	static bool
}

func newEnvScope(parent *envScope, node *yaml.Node) *envScope {
	scope := &envScope{parent: parent, values: map[string]envValue{}}
	if node == nil {
		return scope
	}
	if node.Kind != yaml.MappingNode {
		scope.opaque = true
		return scope
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		name := strings.TrimSpace(node.Content[i].Value)
		valueNode := node.Content[i+1]
		if name == "" {
			continue
		}
		if valueNode.Kind != yaml.ScalarNode || valueNode.Tag == "!!null" {
			scope.values[name] = envValue{}
			continue
		}
		value := valueNode.Value
		scope.values[name] = envValue{value: value, static: !containsExpansion(value)}
	}
	return scope
}

// lookup returns the nearest binding for name and whether it is a static
// literal. An inner dynamic binding shadows an outer literal.
func (s *envScope) lookup(name string) (string, bool) {
	for scope := s; scope != nil; scope = scope.parent {
		if value, ok := scope.values[name]; ok {
			return value.value, value.static
		}
		if scope.opaque {
			return "", false
		}
	}
	return "", false
}

func containsExpansion(value string) bool {
	return strings.Contains(value, "$") || strings.Contains(value, "`") ||
		strings.Contains(value, "{{") || strings.Contains(value, "}}")
}

func yamlMapEntry(node *yaml.Node, key string) (*yaml.Node, *yaml.Node) {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil, nil
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == key {
			return node.Content[i], node.Content[i+1]
		}
	}
	return nil, nil
}

func yamlMapValue(node *yaml.Node, key string) *yaml.Node {
	_, value := yamlMapEntry(node, key)
	return value
}

func scalarValue(node *yaml.Node) string {
	if node == nil || node.Kind != yaml.ScalarNode {
		return ""
	}
	return node.Value
}

// classifyLambdaFunctionTarget validates a resolved --function-name value as a
// Lambda function name, full ARN, or partial ARN.
func classifyLambdaFunctionTarget(base DeployTarget, value string) DeployTarget {
	value = strings.TrimSpace(value)
	switch {
	case lambdaFunctionNamePattern.MatchString(value):
		base.TargetName = value
	case lambdaFunctionARNPattern.MatchString(value):
		parts := lambdaFunctionARNPattern.FindStringSubmatch(value)
		base.TargetRegion, base.TargetAccountID, base.TargetName = parts[1], parts[2], parts[3]
	case lambdaPartialARNPattern.MatchString(value):
		parts := lambdaPartialARNPattern.FindStringSubmatch(value)
		base.TargetAccountID, base.TargetName = parts[1], parts[2]
	default:
		base.EvidenceClass = EvidenceClassDeployTargetUnresolved
		base.Reason = DeployTargetReasonFunctionNameInvalid
		base.TargetRegion = ""
		return base
	}
	base.EvidenceClass = EvidenceClassDeployTarget
	return base
}

func dedupeDeployTargets(rows []DeployTarget) []DeployTarget {
	if len(rows) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(rows))
	out := make([]DeployTarget, 0, len(rows))
	for _, row := range rows {
		key := deployTargetSortKey(row)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, row)
	}
	sort.SliceStable(out, func(i, j int) bool {
		return deployTargetSortKey(out[i]) < deployTargetSortKey(out[j])
	})
	return out
}

func deployTargetSortKey(row DeployTarget) string {
	return strings.Join([]string{
		row.WorkflowPath,
		row.JobName,
		padLine(row.Line),
		row.StepName,
		row.CommandKind,
		row.TargetName,
		row.TargetAccountID,
		row.TargetRegion,
		row.EvidenceClass,
		row.Reason,
	}, "\x00")
}

func padLine(line int) string {
	const width = 8
	digits := []byte("00000000")
	for i := width - 1; i >= 0 && line > 0; i-- {
		digits[i] = byte('0' + line%10)
		line /= 10
	}
	return string(digits)
}
