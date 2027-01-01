// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pack

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/correlation/model"
)

// ErrInvalid wraps every structural or bound violation Validate reports.
var ErrInvalid = errors.New("invalid correlation pack")

var semverRE = regexp.MustCompile(`^\d+\.\d+\.\d+$`)

// Validate checks the pack against the v1 contract: structure, references,
// the closed normalizer and predicate sets, finite confidences, anchored RE2
// regexes, duplicate names, and every hard bound in limits.go. It validates the
// normalized form, so callers need not call Normalized first.
func (p Pack) Validate() error {
	v := newValidator(p.Normalized())
	if err := v.run(); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	return nil
}

type validator struct {
	p       Pack
	inputs  map[string]Input
	rules   map[string]Rule
	indexes map[string]Index
	outputs map[string]Output
}

func newValidator(p Pack) *validator {
	return &validator{
		p:       p,
		inputs:  map[string]Input{},
		rules:   map[string]Rule{},
		indexes: map[string]Index{},
		outputs: map[string]Output{},
	}
}

func checkIdent(what, value string) error {
	if !identRE.MatchString(value) {
		return fmt.Errorf("%s %q must match %s", what, value, identRE)
	}
	return nil
}

func (v *validator) run() error {
	p := v.p
	if p.APIVersion != APIVersion {
		return fmt.Errorf("api_version must be %q, got %q", APIVersion, p.APIVersion)
	}
	if err := v.metadata(); err != nil {
		return err
	}
	if err := v.limits(); err != nil {
		return err
	}
	switch p.TiePolicy {
	case TieAbstainAmbiguous, TieAbstainOnConflict:
	default:
		return fmt.Errorf("unknown tie_policy %q", p.TiePolicy)
	}
	switch p.DuplicatePolicy {
	case "", DuplicateFirstWriterWins, DuplicateLastWriterWins, DuplicateMaxSourceOrderKey:
	default:
		return fmt.Errorf("unknown duplicate_policy %q", p.DuplicatePolicy)
	}
	if !p.TruthCeiling.Valid() {
		return fmt.Errorf("unknown truth_ceiling %q", p.TruthCeiling)
	}
	if p.TruthCeiling.Rank() > CoreTruthCeiling.Rank() {
		return fmt.Errorf("truth_ceiling %q exceeds the core ceiling %q", p.TruthCeiling, CoreTruthCeiling)
	}
	if err := v.declarations(); err != nil {
		return err
	}
	if err := v.rulesStructure(); err != nil {
		return err
	}
	return v.contexts()
}

func (v *validator) metadata() error {
	m := v.p.Metadata
	if err := checkIdent("metadata.name", m.Name); err != nil {
		return err
	}
	if !semverRE.MatchString(m.Version) {
		return fmt.Errorf("metadata.version %q must be MAJOR.MINOR.PATCH", m.Version)
	}
	if err := checkIdent("metadata.domain", m.Domain); err != nil {
		return err
	}
	for what, value := range map[string]string{"metadata.description": m.Description, "metadata.owner": m.Owner} {
		if len(value) > HardMaxTextLength {
			return fmt.Errorf("%s is longer than %d bytes", what, HardMaxTextLength)
		}
	}
	return nil
}

func (v *validator) limits() error {
	l := v.p.Limits
	for _, c := range []struct {
		name       string
		value, max int
	}{
		{"max_rules", l.MaxRules, HardMaxRules},
		{"max_matches", l.MaxMatches, HardMaxMatches},
		{"max_for_each", l.MaxForEach, HardMaxForEach},
		{"max_intents", l.MaxIntents, HardMaxIntents},
		{"max_expression_depth", l.MaxExpressionDepth, HardMaxExpressionDepth},
		{"max_input_facts", l.MaxInputFacts, HardMaxInputFacts},
	} {
		if c.value < 1 || c.value > c.max {
			return fmt.Errorf("limits.%s must be set within [1,%d], got %d", c.name, c.max, c.value)
		}
	}
	return nil
}

func (v *validator) declarations() error {
	p := v.p
	if n := len(p.Inputs); n == 0 || n > HardMaxInputs {
		return fmt.Errorf("pack needs 1..%d inputs, has %d", HardMaxInputs, n)
	}
	for _, in := range p.Inputs {
		if err := checkIdent("input name", in.Name); err != nil {
			return err
		}
		if _, dup := v.inputs[in.Name]; dup {
			return fmt.Errorf("duplicate input name %q", in.Name)
		}
		if err := checkText("input fact_kind", in.FactKind); err != nil {
			return err
		}
		if in.SchemaVersion != "" && !semverRE.MatchString(in.SchemaVersion) {
			return fmt.Errorf("input %q schema_version %q must be MAJOR.MINOR.PATCH", in.Name, in.SchemaVersion)
		}
		if in.Scope != ScopeSame && in.Scope != ScopeCross {
			return fmt.Errorf("input %q has unknown scope %q", in.Name, in.Scope)
		}
		v.inputs[in.Name] = in
	}
	if len(p.Indexes) > HardMaxIndexes || len(p.Outputs) > HardMaxOutputs {
		return fmt.Errorf("pack declares too many indexes (max %d) or outputs (max %d)", HardMaxIndexes, HardMaxOutputs)
	}
	for _, o := range p.Outputs {
		if err := checkIdent("output name", o.Name); err != nil {
			return err
		}
		if _, dup := v.outputs[o.Name]; dup {
			return fmt.Errorf("duplicate output name %q", o.Name)
		}
		v.outputs[o.Name] = o
	}
	return nil
}

func (v *validator) rulesStructure() error {
	p := v.p
	if n := len(p.Rules); n == 0 || n > min(p.Limits.MaxRules, HardMaxRules) {
		return fmt.Errorf("pack needs 1..%d rules (limits.max_rules), has %d", min(p.Limits.MaxRules, HardMaxRules), n)
	}
	hasAdmit := false
	for _, r := range p.Rules {
		if err := checkIdent("rule name", r.Name); err != nil {
			return err
		}
		if _, dup := v.rules[r.Name]; dup {
			return fmt.Errorf("duplicate rule name %q", r.Name)
		}
		v.rules[r.Name] = r
		hasAdmit = hasAdmit || r.Kind == RuleKindAdmit
	}
	if !hasAdmit {
		return errors.New("pack needs at least one admit rule")
	}
	// Indexes reference extract_key rules, so they follow rule registration.
	for _, ix := range p.Indexes {
		if err := checkIdent("index name", ix.Name); err != nil {
			return err
		}
		if _, dup := v.indexes[ix.Name]; dup {
			return fmt.Errorf("duplicate index name %q", ix.Name)
		}
		if err := v.indexSources(ix); err != nil {
			return err
		}
		if ix.ConflictPolicy != ConflictFirstWriterWins && ix.ConflictPolicy != ConflictMarkAmbiguous {
			return fmt.Errorf("index %q has unknown conflict_policy %q", ix.Name, ix.ConflictPolicy)
		}
		v.indexes[ix.Name] = ix
	}
	return nil
}

func (v *validator) indexSources(ix Index) error {
	hasRule, hasRules := ix.Rule != "", len(ix.Rules) > 0
	if hasRule == hasRules {
		return fmt.Errorf("index %q must set exactly one of rule or rules", ix.Name)
	}
	names := []string{ix.Rule}
	if hasRules {
		if len(ix.Rules) > HardMaxFanIn {
			return fmt.Errorf("index %q has more than %d source rules", ix.Name, HardMaxFanIn)
		}
		names = ix.Rules
	}
	seen := make(map[string]struct{}, len(names))
	var scope ScopeMode
	for _, name := range names {
		if _, dup := seen[name]; dup {
			return fmt.Errorf("index %q lists duplicate rule %q", ix.Name, name)
		}
		seen[name] = struct{}{}
		src, ok := v.rules[name]
		if !ok || src.Kind != RuleKindExtractKey {
			return fmt.Errorf("index %q must name an extract_key rule, got %q", ix.Name, name)
		}
		inScope := v.inputs[src.Input].Scope
		if scope == "" {
			scope = inScope
		} else if scope != inScope {
			return fmt.Errorf("index %q source rules must share one input scope mode", ix.Name)
		}
	}
	return nil
}

// contexts validates each rule's own fields, then every output, explain field,
// and the retraction key in the scope of each admit rule that reaches them.
func (v *validator) contexts() error {
	p := v.p
	lim := p.Limits
	emitted := map[string]struct{}{}
	explained := map[string]string{}
	for _, r := range p.Rules {
		if r.Kind == RuleKindExplain {
			if prev, dup := explained[r.For]; dup {
				return fmt.Errorf("explain rules %q and %q both explain admit rule %q", prev, r.Name, r.For)
			}
			explained[r.For] = r.Name
		}
		if err := v.rule(r, emitted); err != nil {
			return fmt.Errorf("rule %q: %w", r.Name, err)
		}
	}
	for name := range v.outputs {
		if _, ok := emitted[name]; !ok {
			return fmt.Errorf("output %q is not emitted by any derive rule", name)
		}
	}
	if p.Retraction.Key == nil {
		return errors.New("retraction.key is required")
	}
	for _, r := range p.Rules {
		if r.Kind != RuleKindAdmit {
			continue
		}
		// Only left, key, and any for_each alias are permitted: a decision with
		// no usable joined side must still carry a retraction key.
		scope := v.retractionRoots(r)
		if err := validateExpr(*p.Retraction.Key, scope, 1, lim.MaxExpressionDepth); err != nil {
			return fmt.Errorf("retraction.key in the scope of admit rule %q (left refs only): %w", r.Name, err)
		}
	}
	return nil
}

// matchRoots returns the reference roots visible downstream of a match rule.
func (v *validator) matchRoots(match Rule) roots {
	left := v.rules[match.Left]
	r := roots{"left": {}, "key": {}}
	if match.Index != "" {
		r["right"] = struct{}{}
	}
	if left.ForEach != nil {
		r[left.ForEach.As] = struct{}{}
	}
	if len(match.Joins) > 0 {
		r["join_status"] = struct{}{}
		for _, j := range match.Joins {
			r[j.As] = struct{}{}
		}
	}
	return r
}

// admitRoots returns the reference roots visible downstream of an admit rule.
func (v *validator) admitRoots(admit Rule) roots {
	src := v.rules[admit.Match]
	if src.Kind == RuleKindRollup {
		left := v.rules[src.Left]
		r := roots{"left": {}, "key": {}, "rollup": {}}
		if left.ForEach != nil {
			r[left.ForEach.As] = struct{}{}
		}
		return r
	}
	return v.matchRoots(src)
}

func (v *validator) retractionRoots(admit Rule) roots {
	src := v.rules[admit.Match]
	left := v.rules[src.Left]
	r := roots{"left": {}, "key": {}}
	if left.ForEach != nil {
		r[left.ForEach.As] = struct{}{}
	}
	return r
}

func (v *validator) rule(r Rule, emitted map[string]struct{}) error {
	lim := v.p.Limits
	switch r.Kind {
	case RuleKindExtractKey:
		if err := onlyFields(r, "input", "key", "for_each", "when"); err != nil {
			return err
		}
		if _, ok := v.inputs[r.Input]; !ok {
			return fmt.Errorf("unknown input %q", r.Input)
		}
		scope := roots{"fact": {}}
		if r.When != nil {
			if err := validatePredicate(*r.When, scope, 1, lim); err != nil {
				return fmt.Errorf("when: %w", err)
			}
		}
		if fe := r.ForEach; fe != nil {
			if err := checkRef(fe.Path, scope); err != nil {
				return err
			}
			if err := checkIdent("for_each as", fe.As); err != nil {
				return err
			}
			if slices.Contains([]string{"fact", "left", "right", "key", "join_status", "rollup"}, fe.As) {
				return fmt.Errorf("for_each as %q shadows a reserved name", fe.As)
			}
			if fe.Max < 1 || fe.Max > lim.MaxForEach {
				return fmt.Errorf("for_each max must be within [1,%d]", lim.MaxForEach)
			}
			scope = scope.with(fe.As)
		}
		if r.Key == nil {
			return errors.New("extract_key requires key")
		}
		return validateExpr(*r.Key, scope, 1, lim.MaxExpressionDepth)
	case RuleKindMatch:
		return v.matchRule(r)
	case RuleKindRollup:
		return v.rollup(r)
	case RuleKindAdmit:
		return v.admit(r)
	case RuleKindDerive:
		return v.derive(r, emitted)
	case RuleKindExplain:
		return v.explain(r)
	default:
		return fmt.Errorf("unknown rule kind %q", r.Kind)
	}
}

func (v *validator) admit(r Rule) error {
	lim := v.p.Limits
	if err := onlyFields(r, "match", "when", "confidence", "min_confidence", "provisional_min_confidence", "group_by"); err != nil {
		return err
	}
	if m, ok := v.rules[r.Match]; !ok || (m.Kind != RuleKindMatch && m.Kind != RuleKindRollup) {
		return fmt.Errorf("match must name a match or rollup rule, got %q", r.Match)
	}
	// Both confidences are required: an omitted one must never read as 0, which
	// would admit at zero confidence.
	for name, value := range map[string]*float64{"confidence": r.Confidence, "min_confidence": r.MinConfidence} {
		if value == nil {
			return fmt.Errorf("%s is required", name)
		}
		if !model.ConfidenceInRange(*value) {
			return fmt.Errorf("%s must be a finite number within [0,1]", name)
		}
	}
	if pm := r.ProvisionalMinConfidence; pm != nil {
		if !model.ConfidenceInRange(*pm) || *pm >= *r.MinConfidence {
			return errors.New("provisional_min_confidence must be finite, within [0,1], and below min_confidence")
		}
	}
	if r.When == nil {
		return errors.New("admit requires when")
	}
	allowed := v.admitRoots(r)
	if err := validatePredicate(*r.When, allowed, 1, lim); err != nil {
		return err
	}
	if r.GroupBy != nil {
		return validateExpr(*r.GroupBy, allowed, 1, lim.MaxExpressionDepth)
	}
	return nil
}

func (v *validator) derive(r Rule, emitted map[string]struct{}) error {
	if err := onlyFields(r, "from", "emit"); err != nil {
		return err
	}
	admit, ok := v.rules[r.From]
	if !ok || admit.Kind != RuleKindAdmit {
		return fmt.Errorf("from must name an admit rule, got %q", r.From)
	}
	if n := len(r.Emit); n == 0 || n > HardMaxFanIn {
		return fmt.Errorf("emit needs 1..%d output names, has %d", HardMaxFanIn, n)
	}
	allowed := v.admitRoots(admit)
	seen := map[string]struct{}{}
	for _, name := range r.Emit {
		out, ok := v.outputs[name]
		if !ok {
			return fmt.Errorf("unknown output %q", name)
		}
		if _, dup := seen[name]; dup {
			return fmt.Errorf("output %q emitted twice", name)
		}
		seen[name] = struct{}{}
		emitted[name] = struct{}{}
		if err := v.output(out, allowed); err != nil {
			return fmt.Errorf("output %q: %w", name, err)
		}
	}
	return nil
}

func (v *validator) output(o Output, allowed roots) error {
	lim := v.p.Limits
	need := func(e *Expr, name string, want bool) error {
		if want != (e != nil) {
			return fmt.Errorf("%s kind %s %s", o.Kind, map[bool]string{true: "requires", false: "forbids"}[want], name)
		}
		if e == nil {
			return nil
		}
		return validateExpr(*e, allowed, 1, lim.MaxExpressionDepth)
	}
	wantID, wantEnds, wantLabel, optLabel, wantProps, allowIdentityKeys := false, false, false, false, false, false
	switch o.Kind {
	case OutputNode:
		wantID, wantLabel, allowIdentityKeys = true, true, true
	case OutputFinding:
		wantID, wantLabel = true, true
	case OutputEdge:
		wantEnds, wantLabel = true, true
	case OutputNodeProperties:
		wantID, optLabel, wantProps, allowIdentityKeys = true, true, true, true
	default:
		return fmt.Errorf("unknown output kind %q", o.Kind)
	}
	if err := need(o.ID, "id", wantID); err != nil {
		return err
	}
	if err := need(o.From, "from", wantEnds); err != nil {
		return err
	}
	if err := need(o.To, "to", wantEnds); err != nil {
		return err
	}
	if wantLabel && o.Label == "" {
		return fmt.Errorf("%s kind requires label", o.Kind)
	}
	if !wantLabel && !optLabel && o.Label != "" {
		return fmt.Errorf("%s kind forbids label", o.Kind)
	}
	if o.Label != "" {
		if err := checkText("label", o.Label); err != nil {
			return err
		}
	}
	if len(o.IdentityKeys) > 0 {
		if !allowIdentityKeys {
			return fmt.Errorf("%s kind forbids identity_keys", o.Kind)
		}
		if o.Label == "" {
			return fmt.Errorf("%s kind identity_keys requires label", o.Kind)
		}
		if len(o.IdentityKeys) > HardMaxFanIn {
			return fmt.Errorf("more than %d identity_keys entries", HardMaxFanIn)
		}
		seenKey := make(map[string]struct{}, len(o.IdentityKeys))
		for _, k := range o.IdentityKeys {
			if err := checkIdent("identity_key", k); err != nil {
				return err
			}
			if _, dup := seenKey[k]; dup {
				return fmt.Errorf("duplicate identity_key %q", k)
			}
			seenKey[k] = struct{}{}
		}
		if o.Kind == OutputNode && len(o.IdentityKeys) > 1 {
			for _, k := range o.IdentityKeys {
				if _, ok := o.Properties[k]; !ok {
					return fmt.Errorf("composite identity_key %q must be set in properties", k)
				}
			}
		}
	}
	if wantProps && len(o.Properties) == 0 && len(o.OptionalProperties) == 0 {
		return fmt.Errorf("%s kind requires properties", o.Kind)
	}
	if err := v.exprMap("property", o.Properties, allowed); err != nil {
		return err
	}
	if err := v.exprMap("optional_property", o.OptionalProperties, allowed); err != nil {
		return err
	}
	for name := range o.OptionalProperties {
		if _, dup := o.Properties[name]; dup {
			return fmt.Errorf("optional_property %q duplicates a required property", name)
		}
	}
	if o.TruthLevel != "" {
		if !o.TruthLevel.Valid() {
			return fmt.Errorf("unknown truth_level %q", o.TruthLevel)
		}
		if o.TruthLevel.Rank() > v.p.TruthCeiling.Rank() {
			return fmt.Errorf("truth_level %q exceeds the pack truth_ceiling %q", o.TruthLevel, v.p.TruthCeiling)
		}
	}
	return nil
}

func (v *validator) exprMap(what string, m map[string]Expr, allowed roots) error {
	if len(m) > HardMaxFanIn {
		return fmt.Errorf("more than %d %s entries", HardMaxFanIn, what)
	}
	for name, e := range m {
		if err := checkIdent(what+" name", name); err != nil {
			return err
		}
		if err := validateExpr(e, allowed, 1, v.p.Limits.MaxExpressionDepth); err != nil {
			return fmt.Errorf("%s %q: %w", what, name, err)
		}
	}
	return nil
}

func (v *validator) explain(r Rule) error {
	if err := onlyFields(r, "for", "message", "fields"); err != nil {
		return err
	}
	admit, ok := v.rules[r.For]
	if !ok || admit.Kind != RuleKindAdmit {
		return fmt.Errorf("for must name an admit rule, got %q", r.For)
	}
	if err := checkText("message", r.Message); err != nil {
		return err
	}
	return v.exprMap("field", r.Fields, v.admitRoots(admit))
}

// onlyFields rejects any rule field outside the allowed set for its kind, so a
// pack cannot carry settings that look meaningful and are silently ignored.
func onlyFields(r Rule, allowed ...string) error {
	set := map[string]bool{}
	for _, a := range allowed {
		set[a] = true
	}
	present := map[string]bool{
		"input": r.Input != "", "key": r.Key != nil, "for_each": r.ForEach != nil,
		"left": r.Left != "", "index": r.Index != "", "max_matches": r.MaxMatches != nil, "joins": len(r.Joins) > 0,
		"items": r.Items != "", "dedup_key": r.DedupKey != nil, "classes": len(r.Classes) > 0,
		"default_class": r.DefaultClass != "", "default_reason": r.DefaultReason != "", "collect": len(r.Collect) > 0,
		"match": r.Match != "", "when": r.When != nil, "confidence": r.Confidence != nil,
		"min_confidence": r.MinConfidence != nil, "provisional_min_confidence": r.ProvisionalMinConfidence != nil,
		"group_by": r.GroupBy != nil, "from": r.From != "", "emit": len(r.Emit) > 0,
		"for": r.For != "", "message": r.Message != "", "fields": len(r.Fields) > 0,
	}
	var stray []string
	for field, isSet := range present {
		if isSet && !set[field] {
			stray = append(stray, field)
		}
	}
	if len(stray) > 0 {
		slices.Sort(stray)
		return fmt.Errorf("%s rules must not set %s", r.Kind, strings.Join(stray, ", "))
	}
	return nil
}
