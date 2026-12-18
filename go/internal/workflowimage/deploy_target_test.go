// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workflowimage

import "testing"

const deployProdWorkflow = `name: deploy-prod
on:
  push:
    branches: [main]
env:
  LAMBDA_NAME: 'acme-user-migration-lambda'
jobs:
  deploy:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - name: Package
        run: |
          npm ci
          zip -r function.zip .
      - name: Deploy
        run: |
          aws lambda update-function-code \
            --function-name "$LAMBDA_NAME" \
            --zip-file fileb://function.zip
`

func TestExtractGitHubActionsDeployTargetsResolvesStaticWorkflowEnv(t *testing.T) {
	t.Parallel()

	rows := ExtractGitHubActionsDeployTargets(".github/workflows/deploy-prod.yml", deployProdWorkflow)
	if len(rows) != 1 {
		t.Fatalf("len(rows) = %d, want 1: %#v", len(rows), rows)
	}
	got := rows[0]
	if got.EvidenceClass != EvidenceClassDeployTarget ||
		got.TargetName != "acme-user-migration-lambda" ||
		got.TargetKind != DeployTargetKindLambdaFunction ||
		got.CommandKind != CommandKindLambdaUpdateFunctionCode ||
		got.JobName != "deploy" ||
		got.StepName != "Deploy" ||
		got.WorkflowPath != ".github/workflows/deploy-prod.yml" {
		t.Fatalf("row = %#v, want resolved lambda deploy target", got)
	}
	if got.Line != 17 {
		t.Fatalf("Line = %d, want 17 (the Deploy step run: key)", got.Line)
	}
}

func TestExtractGitHubActionsDeployTargetsReferenceForms(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		"bare":            `aws lambda update-function-code --function-name $LAMBDA_NAME --zip-file fileb://f.zip`,
		"braced":          `aws lambda update-function-code --function-name ${LAMBDA_NAME} --zip-file fileb://f.zip`,
		"double quoted":   `aws lambda update-function-code --function-name "$LAMBDA_NAME" --zip-file fileb://f.zip`,
		"equals form":     `aws lambda update-function-code --function-name=$LAMBDA_NAME --zip-file fileb://f.zip`,
		"github env expr": `aws lambda update-function-code --function-name ${{ env.LAMBDA_NAME }} --zip-file fileb://f.zip`,
		"literal":         `aws lambda update-function-code --function-name acme-user-migration-lambda --zip-file fileb://f.zip`,
		"full arn":        `aws lambda update-function-code --function-name arn:aws:lambda:us-east-1:123456789012:function:acme-user-migration-lambda --zip-file fileb://f.zip`,
	}
	for name, command := range cases {
		command := command
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			workflow := `jobs:
  deploy:
    env:
      LAMBDA_NAME: acme-user-migration-lambda
    steps:
      - name: Deploy
        run: ` + command + "\n"
			rows := ExtractGitHubActionsDeployTargets(".github/workflows/deploy.yml", workflow)
			if len(rows) != 1 || rows[0].EvidenceClass != EvidenceClassDeployTarget ||
				rows[0].TargetName != "acme-user-migration-lambda" {
				t.Fatalf("rows = %#v, want one resolved acme-user-migration-lambda target", rows)
			}
		})
	}
}

func TestExtractGitHubActionsDeployTargetsParsesARNAccountAndStaticRegion(t *testing.T) {
	t.Parallel()

	rows := ExtractGitHubActionsDeployTargets(".github/workflows/deploy.yml", `jobs:
  arn:
    steps:
      - run: aws lambda update-function-code --function-name arn:aws:lambda:us-west-2:123456789012:function:api --zip-file fileb://f.zip
  region:
    steps:
      - run: aws lambda update-function-code --region us-east-1 --function-name api --zip-file fileb://f.zip
`)
	if len(rows) != 2 {
		t.Fatalf("len(rows) = %d, want 2: %#v", len(rows), rows)
	}
	if rows[0].JobName != "arn" || rows[0].TargetAccountID != "123456789012" ||
		rows[0].TargetRegion != "us-west-2" || rows[0].TargetName != "api" {
		t.Fatalf("rows[0] = %#v, want ARN account/region/name", rows[0])
	}
	if rows[1].JobName != "region" || rows[1].TargetRegion != "us-east-1" ||
		rows[1].TargetAccountID != "" || rows[1].TargetName != "api" {
		t.Fatalf("rows[1] = %#v, want static --region literal", rows[1])
	}
}

func TestExtractGitHubActionsDeployTargetsRejectsDynamicTargets(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		workflow string
		reason   string
	}{
		"github event expression": {
			workflow: `jobs:
  deploy:
    steps:
      - run: aws lambda update-function-code --function-name ${{ github.event.inputs.fn }} --zip-file fileb://f.zip
`,
			reason: DeployTargetReasonFunctionNameDynamic,
		},
		"command substitution": {
			workflow: `jobs:
  deploy:
    steps:
      - run: aws lambda update-function-code --function-name $(cat name.txt) --zip-file fileb://f.zip
`,
			reason: DeployTargetReasonFunctionNameDynamic,
		},
		"unbound variable": {
			workflow: `jobs:
  deploy:
    steps:
      - run: aws lambda update-function-code --function-name "$LAMBDA_NAME" --zip-file fileb://f.zip
`,
			reason: DeployTargetReasonFunctionNameDynamic,
		},
		"env bound to expression": {
			workflow: `env:
  LAMBDA_NAME: ${{ inputs.function }}
jobs:
  deploy:
    steps:
      - run: aws lambda update-function-code --function-name "$LAMBDA_NAME" --zip-file fileb://f.zip
`,
			reason: DeployTargetReasonFunctionNameDynamic,
		},
		"step env shadows workflow literal with expression": {
			workflow: `env:
  LAMBDA_NAME: acme-user-migration-lambda
jobs:
  deploy:
    steps:
      - env:
          LAMBDA_NAME: ${{ matrix.fn }}
        run: aws lambda update-function-code --function-name "$LAMBDA_NAME" --zip-file fileb://f.zip
`,
			reason: DeployTargetReasonFunctionNameDynamic,
		},
		"script reassigns variable": {
			workflow: `env:
  LAMBDA_NAME: acme-user-migration-lambda
jobs:
  deploy:
    steps:
      - run: |
          LAMBDA_NAME=$(jq -r .name config.json)
          aws lambda update-function-code --function-name "$LAMBDA_NAME" --zip-file fileb://f.zip
`,
			reason: DeployTargetReasonFunctionNameDynamic,
		},
		"earlier step rebinds through GITHUB_ENV": {
			workflow: `env:
  LAMBDA_NAME: acme-user-migration-lambda
jobs:
  deploy:
    steps:
      - run: echo "LAMBDA_NAME=other-fn" >> "$GITHUB_ENV"
      - run: aws lambda update-function-code --function-name ${{ env.LAMBDA_NAME }} --zip-file fileb://f.zip
`,
			reason: DeployTargetReasonFunctionNameDynamic,
		},
		"opaque job env": {
			workflow: `env:
  LAMBDA_NAME: acme-user-migration-lambda
jobs:
  deploy:
    env: ${{ fromJSON(needs.setup.outputs.env) }}
    steps:
      - run: aws lambda update-function-code --function-name "$LAMBDA_NAME" --zip-file fileb://f.zip
`,
			reason: DeployTargetReasonFunctionNameDynamic,
		},
		"single quoted variable is not expanded": {
			workflow: `env:
  LAMBDA_NAME: acme-user-migration-lambda
jobs:
  deploy:
    steps:
      - run: aws lambda update-function-code --function-name '$LAMBDA_NAME' --zip-file fileb://f.zip
`,
			reason: DeployTargetReasonFunctionNameInvalid,
		},
		"default operator expansion": {
			workflow: `env:
  LAMBDA_NAME: acme-user-migration-lambda
jobs:
  deploy:
    steps:
      - run: aws lambda update-function-code --function-name ${LAMBDA_NAME:-other} --zip-file fileb://f.zip
`,
			reason: DeployTargetReasonFunctionNameDynamic,
		},
		"missing function name": {
			workflow: `jobs:
  deploy:
    steps:
      - run: aws lambda update-function-code --zip-file fileb://f.zip
`,
			reason: DeployTargetReasonFunctionNameMissing,
		},
	}
	for name, tc := range cases {
		tc := tc
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			rows := ExtractGitHubActionsDeployTargets(".github/workflows/deploy.yml", tc.workflow)
			if len(rows) != 1 {
				t.Fatalf("len(rows) = %d, want 1: %#v", len(rows), rows)
			}
			if rows[0].EvidenceClass != EvidenceClassDeployTargetUnresolved ||
				rows[0].TargetName != "" || rows[0].Reason != tc.reason {
				t.Fatalf("row = %#v, want unresolved reason %q with no target", rows[0], tc.reason)
			}
		})
	}
}

func TestExtractGitHubActionsDeployTargetsIgnoresOtherCommands(t *testing.T) {
	t.Parallel()

	rows := ExtractGitHubActionsDeployTargets(".github/workflows/deploy.yml", `env:
  LAMBDA_NAME: acme-user-migration-lambda
jobs:
  deploy:
    steps:
      - run: aws lambda get-function --function-name "$LAMBDA_NAME"
      - run: aws lambda update-function-configuration --function-name "$LAMBDA_NAME" --timeout 30
      - run: echo aws lambda update-function-code-ish
      - run: docker build -t registry.example.com/team/api:prod .
`)
	if len(rows) != 0 {
		t.Fatalf("rows = %#v, want no deploy targets for non-deploy commands", rows)
	}
}

func TestExtractGitHubActionsDeployTargetsAllowsZipOfCurrentDirectory(t *testing.T) {
	t.Parallel()

	// `zip -r f.zip .` must not be mistaken for a `. FILE` source command.
	rows := ExtractGitHubActionsDeployTargets(".github/workflows/deploy-prod.yml", `env:
  LAMBDA_NAME: acme-user-migration-lambda
jobs:
  deploy:
    steps:
      - run: |
          zip -r f.zip .
          aws lambda update-function-code --function-name "$LAMBDA_NAME" --zip-file fileb://f.zip
`)
	if len(rows) != 1 || rows[0].EvidenceClass != EvidenceClassDeployTarget {
		t.Fatalf("rows = %#v, want one resolved target", rows)
	}
}

func TestExtractGitHubActionsDeployTargetsIgnoresCommentAndEchoMentions(t *testing.T) {
	t.Parallel()

	rows := ExtractGitHubActionsDeployTargets(".github/workflows/deploy.yml", `jobs:
  deploy:
    steps:
      - run: |
          # aws lambda update-function-code --function-name commented-fn --zip-file fileb://f.zip
          echo aws lambda update-function-code --function-name echoed-fn --zip-file fileb://f.zip
          echo "note; aws lambda update-function-code --function-name quoted-fn"
`)
	if len(rows) != 0 {
		t.Fatalf("rows = %#v, want no deploy targets from comments, echo text, or quoted text", rows)
	}
}

func TestExtractGitHubActionsDeployTargetsTrailingCommentCannotOverrideFlags(t *testing.T) {
	t.Parallel()

	rows := ExtractGitHubActionsDeployTargets(".github/workflows/deploy.yml", `jobs:
  deploy:
    steps:
      - run: aws lambda update-function-code --function-name api --region us-east-1 --zip-file fileb://f.zip # --region eu-west-1 --function-name other-fn
`)
	if len(rows) != 1 || rows[0].EvidenceClass != EvidenceClassDeployTarget ||
		rows[0].TargetName != "api" || rows[0].TargetRegion != "us-east-1" {
		t.Fatalf("rows = %#v, want one resolved api/us-east-1 target ignoring the trailing comment", rows)
	}
}

func TestExtractGitHubActionsDeployTargetsQuotedSeparatorsDoNotSplitCommands(t *testing.T) {
	t.Parallel()

	rows := ExtractGitHubActionsDeployTargets(".github/workflows/deploy.yml", `jobs:
  deploy:
    steps:
      - run: |
          echo "a;b|c && aws lambda update-function-code --function-name fake-fn"
          aws lambda update-function-code --function-name real-fn --zip-file fileb://f.zip
`)
	if len(rows) != 1 || rows[0].EvidenceClass != EvidenceClassDeployTarget || rows[0].TargetName != "real-fn" {
		t.Fatalf("rows = %#v, want only the real-fn target (quoted separators must not split)", rows)
	}
}

func TestExtractGitHubActionsDeployTargetsRepeatedFunctionNameFailsClosed(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		"static then dynamic": `aws lambda update-function-code --function-name static-fn --function-name "$DYN" --zip-file fileb://f.zip`,
		"dynamic then static": `aws lambda update-function-code --function-name "$DYN" --function-name static-fn --zip-file fileb://f.zip`,
		"conflicting statics": `aws lambda update-function-code --function-name fn-a --function-name fn-b --zip-file fileb://f.zip`,
		"equals then dynamic": `aws lambda update-function-code --function-name=static-fn --function-name "$DYN" --zip-file fileb://f.zip`,
	}
	for name, command := range cases {
		command := command
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			workflow := "jobs:\n  deploy:\n    steps:\n      - run: " + command + "\n"
			rows := ExtractGitHubActionsDeployTargets(".github/workflows/deploy.yml", workflow)
			if len(rows) != 1 || rows[0].EvidenceClass != EvidenceClassDeployTargetUnresolved || rows[0].TargetName != "" {
				t.Fatalf("rows = %#v, want one unresolved target with no name (repeated --function-name must fail closed)", rows)
			}
		})
	}
}

func TestExtractGitHubActionsDeployTargetsRepeatedIdenticalFunctionNameResolves(t *testing.T) {
	t.Parallel()

	rows := ExtractGitHubActionsDeployTargets(".github/workflows/deploy.yml", `jobs:
  deploy:
    steps:
      - run: aws lambda update-function-code --function-name same-fn --function-name same-fn --zip-file fileb://f.zip
`)
	if len(rows) != 1 || rows[0].EvidenceClass != EvidenceClassDeployTarget || rows[0].TargetName != "same-fn" {
		t.Fatalf("rows = %#v, want one resolved same-fn target", rows)
	}
}

func TestExtractGitHubActionsDeployTargetsMultilineGitHubEnvRebindFailsClosed(t *testing.T) {
	t.Parallel()

	rows := ExtractGitHubActionsDeployTargets(".github/workflows/deploy.yml", `env:
  LAMBDA_NAME: acme-user-migration-lambda
jobs:
  deploy:
    steps:
      - run: |
          echo "LAMBDA_NAME<<EOF" >> "$GITHUB_ENV"
          echo "other-fn" >> "$GITHUB_ENV"
          echo "EOF" >> "$GITHUB_ENV"
      - run: aws lambda update-function-code --function-name ${{ env.LAMBDA_NAME }} --zip-file fileb://f.zip
`)
	if len(rows) != 1 || rows[0].EvidenceClass != EvidenceClassDeployTargetUnresolved ||
		rows[0].Reason != DeployTargetReasonFunctionNameDynamic || rows[0].TargetName != "" {
		t.Fatalf("rows = %#v, want unresolved dynamic target (multiline $GITHUB_ENV rebind)", rows)
	}
}

func TestExtractGitHubActionsDeployTargetsCommandPositionPrefixesResolve(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		"assignment prefix": `AWS_PAGER="" aws lambda update-function-code --function-name api --zip-file fileb://f.zip`,
		"env prefix":        `env AWS_PAGER="" aws lambda update-function-code --function-name api --zip-file fileb://f.zip`,
		"command prefix":    `command aws lambda update-function-code --function-name api --zip-file fileb://f.zip`,
		"after and-and":     `zip -r f.zip . && aws lambda update-function-code --function-name api --zip-file fileb://f.zip`,
	}
	for name, command := range cases {
		command := command
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			workflow := "jobs:\n  deploy:\n    steps:\n      - run: " + command + "\n"
			rows := ExtractGitHubActionsDeployTargets(".github/workflows/deploy.yml", workflow)
			if len(rows) != 1 || rows[0].EvidenceClass != EvidenceClassDeployTarget || rows[0].TargetName != "api" {
				t.Fatalf("rows = %#v, want one resolved api target at command position", rows)
			}
		})
	}
}

func TestExtractGitHubActionsDeployTargetsMalformedYAML(t *testing.T) {
	t.Parallel()

	if rows := ExtractGitHubActionsDeployTargets(".github/workflows/x.yml", "jobs: [\n"); rows != nil {
		t.Fatalf("rows = %#v, want nil for malformed YAML", rows)
	}
}
