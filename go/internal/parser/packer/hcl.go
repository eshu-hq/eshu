// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package packer

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/parser/shared"

	hclv2 "github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
)

var hclSecretAttrPattern = regexp.MustCompile(`(?i)\b(?:vault|env|ssm|(?:aws_)?secretsmanager)\s*\(`)

// Result holds Packer metadata, variables (dependency, secret_reference, and
// source/provisioner rows), and private digest-bound runtime evidence.
type Result struct {
	Variables       []map[string]any
	RuntimeEvidence shared.RuntimeEvidence
	Metadata        map[string]any
}

// ParseHCL extracts Packer HCL2 metadata, baked runtime declarations,
// dependencies, and metadata-only secret references without falling through to
// Terraform block extraction or retaining literal secret defaults.
func ParseHCL(path string, body *hclsyntax.Body, source []byte) Result {
	ev := shared.NewRuntimeEvidence(source)
	if body == nil {
		return Result{RuntimeEvidence: ev}
	}

	secEmitter := newSecretRefEmitter(sourceFormatPackerHCL, "hcl")
	rtEmitter := newRuntimeDepEmitter("hcl", &ev)
	entityNames := newPerLineNameDisambiguator()
	safeVars := make(map[string]string)

	var (
		metaRows       []map[string]any
		sourcesMeta    []map[string]any
		playbooksMeta  []map[string]any
		shellScripts   []string
		postProcessors []string
	)

	// Handle .pkrvars.hcl top-level attributes without emitting literal secrets.
	for _, attr := range sortedHCLAttributes(body.Attributes) {
		extractHCLSecretExpr(attr.Expr, attr.Name, secEmitter)
		if !isSecretKeyName(attr.Name) {
			if str, ok := evalLiteralString(attr.Expr); ok {
				if _, allowed := allowedRuntimeVersionVars[strings.ToLower(attr.Name)]; allowed {
					safeVars[attr.Name] = strings.TrimSpace(str)
					emitAllowlistedRuntimeVar(attr.Name, str, attr.NameRange.Start.Line, "packer_vars", rtEmitter)
				}
			}
		}
	}

	// Pass 1: collect safe allowlisted variables and scan variable/locals for secret refs.
	for _, block := range body.Blocks {
		switch block.Type {
		case "variable":
			if len(block.Labels) == 0 {
				continue
			}
			varName := strings.TrimSpace(block.Labels[0])
			sensitive := false
			if sensAttr := block.Body.Attributes["sensitive"]; sensAttr != nil {
				if v, ok := evalLiteralBool(sensAttr.Expr); ok && v {
					sensitive = true
				}
			}
			if defAttr := block.Body.Attributes["default"]; defAttr != nil {
				extractHCLSecretExpr(defAttr.Expr, "variable."+varName+".default", secEmitter)
				if !sensitive && !isSecretKeyName(varName) {
					if str, ok := evalLiteralString(defAttr.Expr); ok {
						if _, allowed := allowedRuntimeVersionVars[strings.ToLower(varName)]; allowed {
							safeVars[varName] = strings.TrimSpace(str)
							emitAllowlistedRuntimeVar(varName, str, defAttr.NameRange.Start.Line, "packer_vars", rtEmitter)
						}
					}
				}
			}
		case "locals":
			for _, attr := range sortedHCLAttributes(block.Body.Attributes) {
				extractHCLSecretExpr(attr.Expr, "local."+attr.Name, secEmitter)
				if !isSecretKeyName(attr.Name) {
					if str, ok := evalLiteralString(attr.Expr); ok {
						if _, allowed := allowedRuntimeVersionVars[strings.ToLower(attr.Name)]; allowed {
							safeVars[attr.Name] = strings.TrimSpace(str)
							emitAllowlistedRuntimeVar(attr.Name, str, attr.NameRange.Start.Line, "packer_locals", rtEmitter)
						}
					}
				}
			}
		}
	}

	// Pass 2: parse packer, source, and build blocks.
	for _, block := range body.Blocks {
		switch block.Type {
		case "packer":
			if reqAttr := block.Body.Attributes["required_version"]; reqAttr != nil {
				if str, ok := evalLiteralString(reqAttr.Expr); ok {
					rtEmitter.addRuntime("packer", str, "", reqAttr.NameRange.Start.Line)
				}
			}
		case "source":
			if len(block.Labels) < 2 {
				continue
			}
			row, meta := parseHCLSourceBlock(block, safeVars, secEmitter, entityNames)
			metaRows = append(metaRows, row)
			sourcesMeta = append(sourcesMeta, meta)
		case "build":
			for _, attr := range sortedHCLAttributes(block.Body.Attributes) {
				extractHCLSecretExpr(attr.Expr, "build."+attr.Name, secEmitter)
			}
			for _, child := range block.Body.Blocks {
				switch child.Type {
				case "provisioner":
					if len(child.Labels) == 0 {
						continue
					}
					provType := strings.ToLower(strings.TrimSpace(child.Labels[0]))
					parseHCLProvisionerBlock(child, provType, safeVars, secEmitter, rtEmitter, entityNames, &metaRows, &playbooksMeta, &shellScripts)
				case "post-processor":
					if len(child.Labels) == 0 {
						continue
					}
					ppType := strings.TrimSpace(child.Labels[0])
					postProcessors = append(postProcessors, ppType)
					for _, attr := range sortedHCLAttributes(child.Body.Attributes) {
						extractHCLSecretExpr(attr.Expr, "post-processor."+ppType+"."+attr.Name, secEmitter)
					}
					ppLine := child.TypeRange.Start.Line
					metaRows = append(metaRows, map[string]any{
						"name":                  entityNames.next(ppLine, "packer_post_processor:"+ppType),
						"config_kind":           "packer_post_processor",
						"post_processor_type":   ppType,
						"source_format":         sourceFormatPackerHCL,
						"line_number":           ppLine,
						"source_cache_withheld": true,
						"lang":                  "hcl",
					})
				}
			}
		}
	}

	variables := make([]map[string]any, 0, len(metaRows)+len(rtEmitter.deps)+len(secEmitter.rows))
	variables = append(variables, metaRows...)
	variables = append(variables, rtEmitter.deps...)
	variables = append(variables, secEmitter.rows...)

	metadata := buildPackerSummaryMetadata(sourcesMeta, playbooksMeta, shellScripts, postProcessors)
	return Result{
		Variables:       variables,
		RuntimeEvidence: ev,
		Metadata:        metadata,
	}
}

func parseHCLSourceBlock(block *hclsyntax.Block, safeVars map[string]string, secEmitter *secretRefEmitter, entityNames *perLineNameDisambiguator) (map[string]any, map[string]any) {
	builderType := strings.TrimSpace(block.Labels[0])
	sourceName := strings.TrimSpace(block.Labels[1])
	line := block.TypeRange.Start.Line

	for _, attr := range sortedHCLAttributes(block.Body.Attributes) {
		extractHCLSecretExpr(attr.Expr, "source."+builderType+"."+sourceName+"."+attr.Name, secEmitter)
	}

	sourceAMI := hclSafeStringAttr(block.Body.Attributes["source_ami"], safeVars)
	amiName := hclSafeStringAttr(block.Body.Attributes["ami_name"], safeVars)
	region := hclSafeStringAttr(block.Body.Attributes["region"], safeVars)

	filterName := ""
	var filterOwners []string
	for _, child := range block.Body.Blocks {
		if child.Type != "source_ami_filter" {
			continue
		}
		if ownersAttr := child.Body.Attributes["owners"]; ownersAttr != nil {
			filterOwners = evalLiteralStringList(ownersAttr.Expr)
		}
		if filtersAttr := child.Body.Attributes["filters"]; filtersAttr != nil {
			if obj, ok := filtersAttr.Expr.(*hclsyntax.ObjectConsExpr); ok {
				for _, item := range obj.Items {
					if k, ok := evalLiteralString(item.KeyExpr); ok && k == "name" {
						if v, ok := evalLiteralString(item.ValueExpr); ok {
							filterName = resolveSafePackerVars(v, safeVars)
						}
					}
				}
			}
		}
	}

	row := map[string]any{
		"name":                  entityNames.next(line, fmt.Sprintf("packer_source:%s.%s", builderType, sourceName)),
		"config_kind":           "packer_source",
		"builder_type":          builderType,
		"source_name":           sourceName,
		"source_format":         sourceFormatPackerHCL,
		"line_number":           line,
		"source_cache_withheld": true,
		"lang":                  "hcl",
	}
	meta := map[string]any{
		"builder_type": builderType,
		"name":         sourceName,
		"line_number":  line,
	}
	if sourceAMI != "" {
		row["source_ami"] = sourceAMI
		meta["source_ami"] = sourceAMI
	}
	if filterName != "" {
		row["source_ami_filter_name"] = filterName
		meta["source_ami_filter_name"] = filterName
	}
	if len(filterOwners) > 0 {
		row["source_ami_owners"] = strings.Join(filterOwners, ",")
		meta["source_ami_owners"] = filterOwners
	}
	if amiName != "" {
		row["ami_name"] = amiName
		meta["ami_name"] = amiName
	}
	if region != "" {
		row["region"] = region
		meta["region"] = region
	}
	return row, meta
}

func parseHCLProvisionerBlock(
	block *hclsyntax.Block,
	provType string,
	safeVars map[string]string,
	secEmitter *secretRefEmitter,
	rtEmitter *runtimeDepEmitter,
	entityNames *perLineNameDisambiguator,
	metaRows *[]map[string]any,
	playbooksMeta *[]map[string]any,
	shellScripts *[]string,
) {
	line := block.TypeRange.Start.Line
	for _, attr := range sortedHCLAttributes(block.Body.Attributes) {
		extractHCLSecretExpr(attr.Expr, "provisioner."+provType+"."+attr.Name, secEmitter)
	}

	switch provType {
	case "ansible", "ansible-local":
		playbookFile := hclSafeStringAttr(block.Body.Attributes["playbook_file"], safeVars)
		playbookDir := hclSafeStringAttr(block.Body.Attributes["playbook_dir"], safeVars)
		rolePaths := evalLiteralStringList(attrExpr(block.Body.Attributes["role_paths"]))
		row := map[string]any{
			"name":                  entityNames.next(line, fmt.Sprintf("packer_provisioner:%s:%d", provType, line)),
			"config_kind":           "packer_provisioner",
			"provisioner_type":      provType,
			"source_format":         sourceFormatPackerHCL,
			"line_number":           line,
			"source_cache_withheld": true,
			"lang":                  "hcl",
		}
		pbMeta := map[string]any{
			"provisioner_type": provType,
			"line_number":      line,
		}
		if playbookFile != "" {
			row["playbook_file"] = playbookFile
			pbMeta["playbook_file"] = playbookFile
		}
		if playbookDir != "" {
			row["playbook_dir"] = playbookDir
			pbMeta["playbook_dir"] = playbookDir
		}
		if len(rolePaths) > 0 {
			row["role_paths"] = strings.Join(rolePaths, ",")
			pbMeta["role_paths"] = rolePaths
		}
		*metaRows = append(*metaRows, row)
		if playbookFile != "" || playbookDir != "" || len(rolePaths) > 0 {
			*playbooksMeta = append(*playbooksMeta, pbMeta)
		}
	case "shell":
		section := "packer_provisioner:shell"
		if inlineAttr := block.Body.Attributes["inline"]; inlineAttr != nil {
			if tuple, ok := inlineAttr.Expr.(*hclsyntax.TupleConsExpr); ok {
				for _, item := range tuple.Exprs {
					cmdLine := item.Range().Start.Line
					if cmdLine < 1 {
						cmdLine = line
					}
					rawCmd := hclExprTemplateText(item)
					extractShellCommandLine(rawCmd, cmdLine, section, safeVars, rtEmitter)
				}
			}
		}
		if script := hclSafeStringAttr(block.Body.Attributes["script"], safeVars); script != "" {
			*shellScripts = append(*shellScripts, script)
		}
		for _, script := range evalLiteralStringList(attrExpr(block.Body.Attributes["scripts"])) {
			if strings.TrimSpace(script) != "" {
				*shellScripts = append(*shellScripts, strings.TrimSpace(script))
			}
		}
	}
}

func hclSafeStringAttr(attr *hclsyntax.Attribute, safeVars map[string]string) string {
	if attr == nil || hasHCLSecretCall(attr.Expr) {
		return ""
	}
	raw := hclExprTemplateText(attr.Expr)
	resolved := strings.TrimSpace(resolveSafePackerVars(raw, safeVars))
	if hclSecretAttrPattern.MatchString(resolved) {
		return ""
	}
	return resolved
}

func hclExprTemplateText(expr hclsyntax.Expression) string {
	if expr == nil {
		return ""
	}
	if str, ok := evalLiteralString(expr); ok {
		return str
	}
	switch typed := expr.(type) {
	case *hclsyntax.TemplateExpr:
		var b strings.Builder
		for _, part := range typed.Parts {
			b.WriteString(hclExprTemplateText(part))
		}
		return b.String()
	case *hclsyntax.TemplateWrapExpr:
		return hclExprTemplateText(typed.Wrapped)
	case *hclsyntax.ParenthesesExpr:
		return hclExprTemplateText(typed.Expression)
	case *hclsyntax.ScopeTraversalExpr:
		if name, ok := simpleVarTraversalName(typed.Traversal); ok {
			return "${var." + name + "}"
		}
		return "{{}}"
	default:
		return "{{}}"
	}
}

func simpleVarTraversalName(traversal hclv2.Traversal) (string, bool) {
	if len(traversal) != 2 {
		return "", false
	}
	root, ok := traversal[0].(hclv2.TraverseRoot)
	if !ok || root.Name != "var" {
		return "", false
	}
	attr, ok := traversal[1].(hclv2.TraverseAttr)
	if !ok || attr.Name == "" {
		return "", false
	}
	return attr.Name, true
}

type hclSecretCallWalker struct {
	found bool
}

func (w *hclSecretCallWalker) Enter(node hclsyntax.Node) hclv2.Diagnostics {
	if w.found {
		return nil
	}
	if call, ok := node.(*hclsyntax.FunctionCallExpr); ok {
		switch strings.ToLower(strings.TrimSpace(call.Name)) {
		case "vault", "env", "ssm", "secretsmanager", "aws_secretsmanager":
			w.found = true
		}
	}
	return nil
}

func (w *hclSecretCallWalker) Exit(hclsyntax.Node) hclv2.Diagnostics {
	return nil
}

func hasHCLSecretCall(expr hclsyntax.Expression) bool {
	if expr == nil {
		return false
	}
	var walker hclSecretCallWalker
	_ = hclsyntax.Walk(expr, &walker)
	return walker.found
}

func attrExpr(attr *hclsyntax.Attribute) hclsyntax.Expression {
	if attr == nil {
		return nil
	}
	return attr.Expr
}

func sortedHCLAttributes(attrs hclsyntax.Attributes) []*hclsyntax.Attribute {
	out := make([]*hclsyntax.Attribute, 0, len(attrs))
	for _, attr := range attrs {
		out = append(out, attr)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].NameRange.Start.Line != out[j].NameRange.Start.Line {
			return out[i].NameRange.Start.Line < out[j].NameRange.Start.Line
		}
		return out[i].Name < out[j].Name
	})
	return out
}

func buildPackerSummaryMetadata(
	sources []map[string]any,
	playbooks []map[string]any,
	shellScripts []string,
	postProcessors []string,
) map[string]any {
	meta := make(map[string]any)
	if len(sources) > 0 {
		meta["sources"] = sources
	}
	if len(playbooks) > 0 {
		meta["ansible_playbooks"] = playbooks
	}
	if len(shellScripts) > 0 {
		sort.Strings(shellScripts)
		meta["shell_scripts"] = shellScripts
	}
	if len(postProcessors) > 0 {
		sort.Strings(postProcessors)
		meta["post_processors"] = postProcessors
	}
	return meta
}
