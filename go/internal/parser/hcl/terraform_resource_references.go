// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package hcl

import (
	"math/big"
	"strconv"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
)

// resourceReferenceBlocks names, per Terraform resource type, the nested
// singleton blocks whose static HCL reference expressions are captured into
// the row's attribute_references map. Cognito user pool lambda_config
// triggers (for example `user_migration = module.user_migration_lambda.arn`)
// are the consumer evidence #12978 needs before an AWS Cognito scan runs.
//
// References are captured beside, never instead of, the drift walk: the same
// paths stay in unknown_attributes so drift classification keeps its
// "no signal" semantics for non-literal values.
var resourceReferenceBlocks = map[string][]string{
	"aws_cognito_user_pool": {"lambda_config"},
}

// extractResourceReferences returns a dot-path -> static reference map for the
// allowlisted nested blocks of one resource block, or nil when none apply.
// Only pure traversals (`module.x.arn`, `aws_lambda_function.f.arn`,
// `data.x.y.arn`, optionally with literal index keys) are captured; any
// function call, conditional, or interpolated template is skipped so the
// captured value is always a resolvable address, never computed text.
func extractResourceReferences(block *hclsyntax.Block) map[string]any {
	if block == nil || len(block.Labels) < 1 {
		return nil
	}
	blockTypes := resourceReferenceBlocks[block.Labels[0]]
	if len(blockTypes) == 0 {
		return nil
	}
	refs := map[string]any{}
	for _, blockType := range blockTypes {
		for _, nested := range block.Body.Blocks {
			if nested.Type != blockType || len(nested.Labels) > 0 {
				continue
			}
			// First-wins for repeated blocks, matching walkBlockAttributes.
			walkBlockReferences(nested.Body, blockType, refs)
			break
		}
	}
	if len(refs) == 0 {
		return nil
	}
	return refs
}

func walkBlockReferences(body *hclsyntax.Body, prefix string, refs map[string]any) {
	if body == nil {
		return
	}
	for _, item := range sortedAttributes(body.Attributes) {
		if ref, ok := staticReferenceExpression(item.attribute.Expr); ok {
			refs[prefix+"."+item.name] = ref
		}
	}
	seen := map[string]struct{}{}
	for _, nested := range body.Blocks {
		if len(nested.Labels) > 0 {
			continue
		}
		if _, dup := seen[nested.Type]; dup {
			continue
		}
		seen[nested.Type] = struct{}{}
		walkBlockReferences(nested.Body, prefix+"."+nested.Type, refs)
	}
}

// staticReferenceExpression renders a pure HCL traversal as its address text.
func staticReferenceExpression(expr hclsyntax.Expression) (string, bool) {
	switch typed := expr.(type) {
	case *hclsyntax.ScopeTraversalExpr:
		return renderStaticTraversal(typed.Traversal)
	case *hclsyntax.TemplateWrapExpr:
		// "${module.x.arn}" is a single interpolation of a traversal.
		return staticReferenceExpression(typed.Wrapped)
	default:
		return "", false
	}
}

func renderStaticTraversal(traversal hcl.Traversal) (string, bool) {
	if len(traversal) < 2 {
		return "", false
	}
	var builder strings.Builder
	for i, step := range traversal {
		switch typed := step.(type) {
		case hcl.TraverseRoot:
			if i != 0 {
				return "", false
			}
			builder.WriteString(typed.Name)
		case hcl.TraverseAttr:
			builder.WriteString(".")
			builder.WriteString(typed.Name)
		case hcl.TraverseIndex:
			key, ok := renderTraversalIndexKey(typed.Key)
			if !ok {
				return "", false
			}
			builder.WriteString("[")
			builder.WriteString(key)
			builder.WriteString("]")
		default:
			return "", false
		}
	}
	return builder.String(), true
}

func renderTraversalIndexKey(key cty.Value) (string, bool) {
	if !key.IsKnown() || key.IsNull() {
		return "", false
	}
	switch key.Type() {
	case cty.String:
		return strconv.Quote(key.AsString()), true
	case cty.Number:
		if i, acc := key.AsBigFloat().Int64(); acc == big.Exact {
			return strconv.FormatInt(i, 10), true
		}
	}
	return "", false
}
