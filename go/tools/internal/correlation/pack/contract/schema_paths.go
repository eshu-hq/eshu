// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contract

import (
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
)

// jsonSchemaNode is the minimal JSON Schema subset needed to statically resolve
// dotted payload attribute paths and array element schemas (for_each /
// aggregate).
type jsonSchemaNode struct {
	Type                 any                       `json:"type"`
	Properties           map[string]jsonSchemaNode `json:"properties"`
	Items                *jsonSchemaNode           `json:"items"`
	AdditionalProperties any                       `json:"additionalProperties"`
}

func (n jsonSchemaNode) hasType(want string) bool {
	switch v := n.Type.(type) {
	case string:
		return v == want
	case []any:
		for _, elt := range v {
			if s, ok := elt.(string); ok && s == want {
				return true
			}
		}
	}
	return false
}

// additionalPropertiesSchema returns the value schema when additionalProperties
// is a JSON object schema (e.g. map[string]string tags), or nil when it is a
// boolean or absent.
func (n jsonSchemaNode) additionalPropertiesSchema() *jsonSchemaNode {
	m, ok := n.AdditionalProperties.(map[string]any)
	if !ok {
		return nil
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return nil
	}
	var sub jsonSchemaNode
	if err := json.Unmarshal(raw, &sub); err != nil {
		return nil
	}
	return &sub
}

type schemaLoader struct {
	schemaDir string
	cache     map[string]*jsonSchemaNode
	errs      map[string]error
}

func newSchemaLoader(schemaDir string) *schemaLoader {
	return &schemaLoader{
		schemaDir: schemaDir,
		cache:     map[string]*jsonSchemaNode{},
		errs:      map[string]error{},
	}
}

func (l *schemaLoader) load(info FactKindInfo) (*jsonSchemaNode, string, error) {
	if strings.TrimSpace(info.PayloadSchema) == "" {
		return nil, "", fmt.Errorf("fact_kind %q has no registered payload_schema in fact-kind-registry", info.Kind)
	}
	fileName := path.Base(info.PayloadSchema)
	if node, ok := l.cache[fileName]; ok {
		return node, fileName, nil
	}
	if err, ok := l.errs[fileName]; ok {
		return nil, fileName, err
	}
	abs := filepath.Join(l.schemaDir, fileName)
	raw, err := os.ReadFile(abs) // #nosec G304 -- schemaDir is a configured tool path + validated basename.
	if err != nil {
		wrapped := fmt.Errorf("read JSON Schema %s for fact_kind %q: %w", fileName, info.Kind, err)
		l.errs[fileName] = wrapped
		return nil, fileName, wrapped
	}
	var root jsonSchemaNode
	if err := json.Unmarshal(raw, &root); err != nil {
		wrapped := fmt.Errorf("parse JSON Schema %s for fact_kind %q: %w", fileName, info.Kind, err)
		l.errs[fileName] = wrapped
		return nil, fileName, wrapped
	}
	l.cache[fileName] = &root
	return &root, fileName, nil
}

// rootBinding maps an in-scope reference root name (fact, left, right, or a
// for_each/aggregate element alias) to either a fact-kind envelope or a bound
// JSON Schema sub-node.
type rootBinding struct {
	isFact    bool
	factKind  string
	aliasNode *jsonSchemaNode
	aliasFile string
}

type pathValidator struct {
	packPath   string
	p          pack.Pack
	factKinds  map[string]FactKindInfo
	loader     *schemaLoader
	inputs     map[string]pack.Input
	rules      map[string]pack.Rule
	indexes    map[string]pack.Index
	outputs    map[string]pack.Output
	violations []Violation
}

func validatePackPayloadPaths(dp DiscoveredPack, factKinds map[string]FactKindInfo, loader *schemaLoader) []Violation {
	p := dp.Pack.Normalized()
	pv := &pathValidator{
		packPath:  dp.RelPath,
		p:         p,
		factKinds: factKinds,
		loader:    loader,
		inputs:    make(map[string]pack.Input, len(p.Inputs)),
		rules:     make(map[string]pack.Rule, len(p.Rules)),
		indexes:   make(map[string]pack.Index, len(p.Indexes)),
		outputs:   make(map[string]pack.Output, len(p.Outputs)),
	}
	for _, in := range p.Inputs {
		pv.inputs[in.Name] = in
	}
	for _, r := range p.Rules {
		pv.rules[r.Name] = r
	}
	for _, ix := range p.Indexes {
		pv.indexes[ix.Name] = ix
	}
	for _, o := range p.Outputs {
		pv.outputs[o.Name] = o
	}

	// Validate extract_key rules first and remember each for_each element schema
	// so downstream admit/derive/explain/retraction scopes can validate alias
	// references accurately.
	forEachSchemas := map[string]rootBinding{}
	for _, r := range p.Rules {
		if r.Kind != pack.RuleKindExtractKey {
			continue
		}
		loc := fmt.Sprintf("rules.%s", r.Name)
		in, ok := pv.inputs[r.Input]
		if !ok {
			continue
		}
		scope := map[string]rootBinding{
			"fact": {isFact: true, factKind: in.FactKind},
		}
		if r.When != nil {
			pv.validatePredicate(loc+".when", *r.When, scope)
		}
		if r.ForEach != nil {
			elemNode, elemFile, resolved := pv.resolveArrayElement(loc+".for_each.path", r.ForEach.Path, scope)
			if resolved {
				binding := rootBinding{factKind: in.FactKind, aliasNode: elemNode, aliasFile: elemFile}
				scope[r.ForEach.As] = binding
				forEachSchemas[r.Name] = binding
			}
		}
		if r.Key != nil {
			pv.validateExpr(loc+".key", *r.Key, scope)
		}
	}

	for _, r := range p.Rules {
		pv.validateRulePayloadPaths(r, forEachSchemas)
	}

	if p.Retraction.Key != nil {
		for _, r := range p.Rules {
			if r.Kind != pack.RuleKindAdmit {
				continue
			}
			scope := pv.admitScope(r, forEachSchemas)
			delete(scope, "right")
			pv.validateExpr(fmt.Sprintf("retraction.key[%s]", r.Name), *p.Retraction.Key, scope)
		}
	}

	return pv.violations
}

func (pv *pathValidator) validateRulePayloadPaths(r pack.Rule, forEachSchemas map[string]rootBinding) {
	loc := fmt.Sprintf("rules.%s", r.Name)
	switch r.Kind {
	case pack.RuleKindExtractKey:
		// extract_key rules were validated above.
	case pack.RuleKindMatch:
		scope := pv.matchBaseScope(r, forEachSchemas)
		for i, j := range r.Joins {
			pv.validateExpr(fmt.Sprintf("%s.joins[%d].key", loc, i), *j.Key, scope)
			if fk, ok := pv.indexFactKind(j.Index); ok {
				scope[j.As] = rootBinding{isFact: true, factKind: fk}
			}
		}
	case pack.RuleKindRollup:
		if itemMatch, ok := pv.rules[r.Items]; ok {
			itemScope := pv.matchScope(itemMatch, forEachSchemas)
			if r.DedupKey != nil {
				pv.validateExpr(loc+".dedup_key", *r.DedupKey, itemScope)
			}
			for i, c := range r.Classes {
				if c.When != nil {
					pv.validatePredicate(fmt.Sprintf("%s.classes[%d].when", loc, i), *c.When, itemScope)
				}
			}
			colKeys := make([]string, 0, len(r.Collect))
			for k := range r.Collect {
				colKeys = append(colKeys, k)
			}
			slices.Sort(colKeys)
			for _, k := range colKeys {
				if col := r.Collect[k]; col.Expr != nil {
					pv.validateExpr(loc+".collect."+k+".expr", *col.Expr, itemScope)
				}
			}
		}
	case pack.RuleKindAdmit:
		scope := pv.admitScope(r, forEachSchemas)
		if r.When != nil {
			pv.validatePredicate(loc+".when", *r.When, scope)
		}
		if r.GroupBy != nil {
			pv.validateExpr(loc+".group_by", *r.GroupBy, scope)
		}
	case pack.RuleKindDerive:
		admit, ok := pv.rules[r.From]
		if !ok {
			return
		}
		scope := pv.admitScope(admit, forEachSchemas)
		for _, outName := range r.Emit {
			o, ok := pv.outputs[outName]
			if !ok {
				continue
			}
			pv.validateOutputPayloadPaths(fmt.Sprintf("%s->outputs.%s", loc, o.Name), o, scope)
		}
	case pack.RuleKindExplain:
		admit, ok := pv.rules[r.For]
		if !ok {
			return
		}
		scope := pv.admitScope(admit, forEachSchemas)
		fieldKeys := make([]string, 0, len(r.Fields))
		for k := range r.Fields {
			fieldKeys = append(fieldKeys, k)
		}
		slices.Sort(fieldKeys)
		for _, k := range fieldKeys {
			pv.validateExpr(loc+".fields."+k, r.Fields[k], scope)
		}
	}
}

func (pv *pathValidator) validateOutputPayloadPaths(outLoc string, o pack.Output, scope map[string]rootBinding) {
	if o.ID != nil {
		pv.validateExpr(outLoc+".id", *o.ID, scope)
	}
	if o.From != nil {
		pv.validateExpr(outLoc+".from", *o.From, scope)
	}
	fromKeys := make([]string, 0, len(o.FromKeys))
	for k := range o.FromKeys {
		fromKeys = append(fromKeys, k)
	}
	slices.Sort(fromKeys)
	for _, k := range fromKeys {
		pv.validateExpr(outLoc+".from_keys."+k, o.FromKeys[k], scope)
	}
	if o.To != nil {
		pv.validateExpr(outLoc+".to", *o.To, scope)
	}
	toKeys := make([]string, 0, len(o.ToKeys))
	for k := range o.ToKeys {
		toKeys = append(toKeys, k)
	}
	slices.Sort(toKeys)
	for _, k := range toKeys {
		pv.validateExpr(outLoc+".to_keys."+k, o.ToKeys[k], scope)
	}
	propKeys := make([]string, 0, len(o.Properties))
	for k := range o.Properties {
		propKeys = append(propKeys, k)
	}
	slices.Sort(propKeys)
	for _, k := range propKeys {
		pv.validateExpr(outLoc+".properties."+k, o.Properties[k], scope)
	}
	optKeys := make([]string, 0, len(o.OptionalProperties))
	for k := range o.OptionalProperties {
		optKeys = append(optKeys, k)
	}
	slices.Sort(optKeys)
	for _, k := range optKeys {
		pv.validateExpr(outLoc+".optional_properties."+k, o.OptionalProperties[k], scope)
	}
}

func (pv *pathValidator) indexFactKind(indexName string) (string, bool) {
	ix, ok := pv.indexes[indexName]
	if !ok {
		return "", false
	}
	ruleNames := ix.Rules
	if len(ruleNames) == 0 && ix.Rule != "" {
		ruleNames = []string{ix.Rule}
	}
	factKind := ""
	for _, rn := range ruleNames {
		r, ok := pv.rules[rn]
		if !ok {
			return "", false
		}
		in, ok := pv.inputs[r.Input]
		if !ok {
			return "", false
		}
		if factKind == "" {
			factKind = in.FactKind
		} else if factKind != in.FactKind {
			return "", false
		}
	}
	return factKind, factKind != ""
}

func (pv *pathValidator) matchBaseScope(matchRule pack.Rule, forEachSchemas map[string]rootBinding) map[string]rootBinding {
	scope := map[string]rootBinding{}
	if leftRule, ok := pv.rules[matchRule.Left]; ok {
		if in, ok := pv.inputs[leftRule.Input]; ok {
			scope["left"] = rootBinding{isFact: true, factKind: in.FactKind}
		}
		if leftRule.ForEach != nil {
			if b, ok := forEachSchemas[leftRule.Name]; ok {
				scope[leftRule.ForEach.As] = b
			}
		}
	}
	if matchRule.Index != "" {
		if fk, ok := pv.indexFactKind(matchRule.Index); ok {
			scope["right"] = rootBinding{isFact: true, factKind: fk}
		}
	}
	return scope
}

func (pv *pathValidator) matchScope(matchRule pack.Rule, forEachSchemas map[string]rootBinding) map[string]rootBinding {
	scope := pv.matchBaseScope(matchRule, forEachSchemas)
	for _, j := range matchRule.Joins {
		if fk, ok := pv.indexFactKind(j.Index); ok {
			scope[j.As] = rootBinding{isFact: true, factKind: fk}
		}
	}
	return scope
}

func (pv *pathValidator) admitScope(admit pack.Rule, forEachSchemas map[string]rootBinding) map[string]rootBinding {
	srcRule, ok := pv.rules[admit.Match]
	if !ok {
		return map[string]rootBinding{}
	}
	if srcRule.Kind == pack.RuleKindRollup {
		scope := map[string]rootBinding{}
		if leftRule, ok := pv.rules[srcRule.Left]; ok {
			if in, ok := pv.inputs[leftRule.Input]; ok {
				scope["left"] = rootBinding{isFact: true, factKind: in.FactKind}
			}
			if leftRule.ForEach != nil {
				if b, ok := forEachSchemas[leftRule.Name]; ok {
					scope[leftRule.ForEach.As] = b
				}
			}
		}
		return scope
	}
	return pv.matchScope(srcRule, forEachSchemas)
}

func (pv *pathValidator) validateExpr(loc string, e pack.Expr, scope map[string]rootBinding) {
	if e.Ref != "" {
		pv.validateRef(loc, e.Ref, scope)
	}
	for i, c := range e.Coalesce {
		pv.validateExpr(fmt.Sprintf("%s.coalesce[%d]", loc, i), c, scope)
	}
	for i, c := range e.Concat {
		pv.validateExpr(fmt.Sprintf("%s.concat[%d]", loc, i), c, scope)
	}
	if e.StableID != nil {
		for i, part := range e.StableID.Parts {
			pv.validateExpr(fmt.Sprintf("%s.stable_id.parts[%d]", loc, i), part, scope)
		}
		fieldKeys := make([]string, 0, len(e.StableID.Fields))
		for k := range e.StableID.Fields {
			fieldKeys = append(fieldKeys, k)
		}
		slices.Sort(fieldKeys)
		for _, k := range fieldKeys {
			pv.validateExpr(fmt.Sprintf("%s.stable_id.fields.%s", loc, k), e.StableID.Fields[k], scope)
		}
	}
}

func (pv *pathValidator) validatePredicate(loc string, pr pack.Predicate, scope map[string]rootBinding) {
	if pr.Left != nil {
		pv.validateExpr(loc+".left", *pr.Left, scope)
	}
	if pr.Right != nil {
		pv.validateExpr(loc+".right", *pr.Right, scope)
	}
	if pr.Op == pack.PredListEmpty {
		pv.validateRef(loc+".over", pr.Over, scope)
		return
	}
	if pr.Op == pack.PredAggregate {
		elemNode, elemFile, resolved := pv.resolveArrayElement(loc+".over", pr.Over, scope)
		childScope := make(map[string]rootBinding, len(scope)+1)
		for k, v := range scope {
			childScope[k] = v
		}
		if resolved {
			// Preserve originating fact kind if the list root was bound.
			rootName := strings.Split(pr.Over, ".")[0]
			childScope[pr.As] = rootBinding{
				factKind:  scope[rootName].factKind,
				aliasNode: elemNode,
				aliasFile: elemFile,
			}
		}
		for i, child := range pr.Of {
			pv.validatePredicate(fmt.Sprintf("%s.of[%d]", loc, i), child, childScope)
		}
		return
	}
	for i, child := range pr.Of {
		pv.validatePredicate(fmt.Sprintf("%s.of[%d]", loc, i), child, scope)
	}
}

// resolveArrayElement validates that ref resolves to an array-typed JSON Schema
// node with an items schema and returns that element schema.
func (pv *pathValidator) resolveArrayElement(loc, ref string, scope map[string]rootBinding) (*jsonSchemaNode, string, bool) {
	node, schemaFile, factKind, ok := pv.resolveRefNode(loc, ref, scope)
	if !ok || node == nil {
		return nil, "", false
	}
	if !node.hasType("array") || node.Items == nil {
		pv.violations = append(pv.violations, Violation{
			PackPath: pv.packPath,
			Location: loc,
			Kind:     "invalid_payload_field_path",
			FactKind: factKind,
			Message:  fmt.Sprintf("path %q on fact_kind %q (%s) is not an array with items schema", ref, factKind, schemaFile),
		})
		return nil, "", false
	}
	return node.Items, schemaFile, true
}

func (pv *pathValidator) validateRef(loc, ref string, scope map[string]rootBinding) {
	_, _, _, _ = pv.resolveRefNode(loc, ref, scope)
}

func (pv *pathValidator) resolveRefNode(loc, ref string, scope map[string]rootBinding) (*jsonSchemaNode, string, string, bool) {
	segments := strings.Split(ref, ".")
	if len(segments) == 0 {
		return nil, "", "", false
	}
	root := segments[0]
	if root == "key" {
		return nil, "", "", false
	}
	binding, ok := scope[root]
	if !ok {
		// Unbound roots are either already flagged (e.g. a broken for_each
		// path) or caught by pack.Validate.
		return nil, "", "", false
	}

	var cur *jsonSchemaNode
	var schemaFile string
	var attrSegs []string

	if binding.isFact {
		if len(segments) < 2 {
			return nil, "", "", false
		}
		switch segments[1] {
		case "id", "kind", "scope_id":
			if len(segments) > 2 {
				pv.violations = append(pv.violations, Violation{
					PackPath: pv.packPath,
					Location: loc,
					Kind:     "invalid_payload_field_path",
					FactKind: binding.factKind,
					Message:  fmt.Sprintf("envelope field %q cannot be descended into (ref %q)", segments[1], ref),
				})
				return nil, "", "", false
			}
			return nil, "", "", false
		case "attributes":
			if len(segments) < 3 {
				pv.violations = append(pv.violations, Violation{
					PackPath: pv.packPath,
					Location: loc,
					Kind:     "invalid_payload_field_path",
					FactKind: binding.factKind,
					Message:  fmt.Sprintf("ref %q must name a field under attributes", ref),
				})
				return nil, "", "", false
			}
			info, known := pv.factKinds[binding.factKind]
			if !known {
				// Already reported as unknown_fact_kind by registry validation.
				return nil, "", "", false
			}
			loaded, file, err := pv.loader.load(info)
			if err != nil {
				pv.violations = append(pv.violations, Violation{
					PackPath: pv.packPath,
					Location: loc,
					Kind:     "missing_payload_schema",
					FactKind: binding.factKind,
					Message:  fmt.Sprintf("cannot verify ref %q: %v", ref, err),
				})
				return nil, "", "", false
			}
			cur = loaded
			schemaFile = file
			attrSegs = segments[2:]
		default:
			pv.violations = append(pv.violations, Violation{
				PackPath: pv.packPath,
				Location: loc,
				Kind:     "invalid_payload_field_path",
				FactKind: binding.factKind,
				Message:  fmt.Sprintf("unknown fact field %q in ref %q (expected id, kind, scope_id, or attributes.<path>)", segments[1], ref),
			})
			return nil, "", "", false
		}
	} else {
		cur = binding.aliasNode
		schemaFile = binding.aliasFile
		attrSegs = segments[1:]
	}

	if cur == nil {
		return nil, "", "", false
	}
	walked := make([]string, 0, len(attrSegs))
	for _, seg := range attrSegs {
		if len(cur.Properties) > 0 {
			next, exists := cur.Properties[seg]
			if !exists {
				// Resource schemas (such as aws_resource.v1.schema.json) carry
				// scanner-specific nested fields under a top-level "attributes"
				// bag permitted by additionalProperties: true, while top-level
				// payload field names remain strictly validated against
				// properties so typos fail closed.
				if len(walked) == 0 && seg == "attributes" && len(attrSegs) >= 2 {
					if allowed, ok := cur.AdditionalProperties.(bool); ok && allowed {
						return nil, schemaFile, binding.factKind, false
					}
				}
				pv.violations = append(pv.violations, Violation{
					PackPath: pv.packPath,
					Location: loc,
					Kind:     "undeclared_payload_field",
					FactKind: binding.factKind,
					Message: fmt.Sprintf("ref %q references undeclared field %q on fact_kind %q (schema %s)",
						ref, strings.Join(append(walked, seg), "."), binding.factKind, schemaFile),
				})
				return nil, schemaFile, binding.factKind, false
			}
			walked = append(walked, seg)
			copyNext := next
			cur = &copyNext
			continue
		}
		if sub := cur.additionalPropertiesSchema(); sub != nil {
			walked = append(walked, seg)
			cur = sub
			continue
		}
		if allowed, ok := cur.AdditionalProperties.(bool); ok && allowed {
			return nil, schemaFile, binding.factKind, false
		}
		pv.violations = append(pv.violations, Violation{
			PackPath: pv.packPath,
			Location: loc,
			Kind:     "undeclared_payload_field",
			FactKind: binding.factKind,
			Message: fmt.Sprintf("ref %q descends into non-object field %q at segment %q on fact_kind %q (schema %s)",
				ref, strings.Join(walked, "."), seg, binding.factKind, schemaFile),
		})
		return nil, schemaFile, binding.factKind, false
	}
	return cur, schemaFile, binding.factKind, true
}
