// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pack

// Pack is one correlation-pack/v1 document. Every field carries both json and
// yaml tags with identical names so one typed shape serves both encodings and
// the committed JSON Schema.
type Pack struct {
	APIVersion   string     `json:"api_version" yaml:"api_version"`
	Metadata     Metadata   `json:"metadata" yaml:"metadata"`
	Inputs       []Input    `json:"inputs" yaml:"inputs"`
	Indexes      []Index    `json:"indexes,omitempty" yaml:"indexes,omitempty"`
	Rules        []Rule     `json:"rules" yaml:"rules"`
	TiePolicy    TiePolicy  `json:"tie_policy,omitempty" yaml:"tie_policy,omitempty"`
	TruthCeiling TruthLevel `json:"truth_ceiling,omitempty" yaml:"truth_ceiling,omitempty"`
	Limits       Limits     `json:"limits" yaml:"limits"`
	Outputs      []Output   `json:"outputs,omitempty" yaml:"outputs,omitempty"`
	Retraction   Retraction `json:"retraction" yaml:"retraction"`
}

// Metadata identifies and owns a pack.
type Metadata struct {
	Name        string `json:"name" yaml:"name"`
	Version     string `json:"version" yaml:"version"`
	Domain      string `json:"domain" yaml:"domain"`
	Description string `json:"description,omitempty" yaml:"description,omitempty"`
	Owner       string `json:"owner,omitempty" yaml:"owner,omitempty"`
}

// Input declares one fact kind a pack reads. SchemaVersion is optional; when
// set it pins the minimum compatible MAJOR.MINOR.PATCH fact schema version the
// pack expects and is verified against specs/fact-kind-registry.v1.yaml.
type Input struct {
	Name          string    `json:"name" yaml:"name"`
	FactKind      string    `json:"fact_kind" yaml:"fact_kind"`
	SchemaVersion string    `json:"schema_version,omitempty" yaml:"schema_version,omitempty"`
	Scope         ScopeMode `json:"scope,omitempty" yaml:"scope,omitempty"`
}

// Index buckets the keyed records of one extract_key rule so match rules can
// look them up. Scope behaviour comes from the source rule's input.
type Index struct {
	Name           string         `json:"name" yaml:"name"`
	Rule           string         `json:"rule" yaml:"rule"`
	ConflictPolicy ConflictPolicy `json:"conflict_policy,omitempty" yaml:"conflict_policy,omitempty"`
}

// Rule is one pipeline step. Only the fields of its Kind may be set; the
// validator rejects the rest. Confidence, MinConfidence, and MaxMatches are
// pointers so an omitted field is distinguishable from an explicit zero: an
// admit rule must state both confidences and a match rule must state
// max_matches, and a stray zero on any other kind is still rejected.
type Rule struct {
	Name string   `json:"name" yaml:"name"`
	Kind RuleKind `json:"kind" yaml:"kind"`

	// extract_key
	Input   string   `json:"input,omitempty" yaml:"input,omitempty"`
	Key     *Expr    `json:"key,omitempty" yaml:"key,omitempty"`
	ForEach *ForEach `json:"for_each,omitempty" yaml:"for_each,omitempty"`

	// match
	Left       string `json:"left,omitempty" yaml:"left,omitempty"`
	Index      string `json:"index,omitempty" yaml:"index,omitempty"`
	MaxMatches *int   `json:"max_matches,omitempty" yaml:"max_matches,omitempty"`

	// admit
	Match                    string     `json:"match,omitempty" yaml:"match,omitempty"`
	When                     *Predicate `json:"when,omitempty" yaml:"when,omitempty"`
	Confidence               *float64   `json:"confidence,omitempty" yaml:"confidence,omitempty"`
	MinConfidence            *float64   `json:"min_confidence,omitempty" yaml:"min_confidence,omitempty"`
	ProvisionalMinConfidence *float64   `json:"provisional_min_confidence,omitempty" yaml:"provisional_min_confidence,omitempty"`
	GroupBy                  *Expr      `json:"group_by,omitempty" yaml:"group_by,omitempty"`

	// derive
	From string   `json:"from,omitempty" yaml:"from,omitempty"`
	Emit []string `json:"emit,omitempty" yaml:"emit,omitempty"`

	// explain
	For     string          `json:"for,omitempty" yaml:"for,omitempty"`
	Message string          `json:"message,omitempty" yaml:"message,omitempty"`
	Fields  map[string]Expr `json:"fields,omitempty" yaml:"fields,omitempty"`
}

// ForEach iterates a list attribute of the fact, binding each element to As.
type ForEach struct {
	Path string `json:"path" yaml:"path"`
	As   string `json:"as" yaml:"as"`
	Max  int    `json:"max" yaml:"max"`
}

// Expr yields one string. Exactly one source (ref, literal, coalesce,
// stable_id) must be set; Normalize then runs left to right.
type Expr struct {
	Ref       string       `json:"ref,omitempty" yaml:"ref,omitempty"`
	Literal   *string      `json:"literal,omitempty" yaml:"literal,omitempty"`
	Coalesce  []Expr       `json:"coalesce,omitempty" yaml:"coalesce,omitempty"`
	StableID  *StableID    `json:"stable_id,omitempty" yaml:"stable_id,omitempty"`
	Normalize []Normalizer `json:"normalize,omitempty" yaml:"normalize,omitempty"`
}

// StableID hashes its parts into a deterministic identifier.
type StableID struct {
	Namespace string `json:"namespace" yaml:"namespace"`
	Parts     []Expr `json:"parts" yaml:"parts"`
}

// Normalizer is one step of the closed normalizer set.
type Normalizer struct {
	Op      NormalizerOp `json:"op" yaml:"op"`
	Arg     string       `json:"arg,omitempty" yaml:"arg,omitempty"`
	Pattern string       `json:"pattern,omitempty" yaml:"pattern,omitempty"`
	Group   int          `json:"group,omitempty" yaml:"group,omitempty"`
}

// Predicate is a three-valued condition. See the PredicateOp constants.
type Predicate struct {
	Op     PredicateOp   `json:"op" yaml:"op"`
	Left   *Expr         `json:"left,omitempty" yaml:"left,omitempty"`
	Right  *Expr         `json:"right,omitempty" yaml:"right,omitempty"`
	Values []string      `json:"values,omitempty" yaml:"values,omitempty"`
	Of     []Predicate   `json:"of,omitempty" yaml:"of,omitempty"`
	Over   string        `json:"over,omitempty" yaml:"over,omitempty"`
	As     string        `json:"as,omitempty" yaml:"as,omitempty"`
	Mode   AggregateMode `json:"mode,omitempty" yaml:"mode,omitempty"`
	Max    int           `json:"max,omitempty" yaml:"max,omitempty"`
}

// Output is one intent template a derive rule emits for admitted candidates.
// IdentityKeys is optional on node and node_properties outputs; when omitted on
// a labelled node/node_properties output it defaults to ["uid"] for static
// graph identity-key validation against graph.IdentityKeyGroupsForLabel.
type Output struct {
	Name         string          `json:"name" yaml:"name"`
	Kind         OutputKind      `json:"kind" yaml:"kind"`
	Label        string          `json:"label,omitempty" yaml:"label,omitempty"`
	IdentityKeys []string        `json:"identity_keys,omitempty" yaml:"identity_keys,omitempty"`
	ID           *Expr           `json:"id,omitempty" yaml:"id,omitempty"`
	From         *Expr           `json:"from,omitempty" yaml:"from,omitempty"`
	To           *Expr           `json:"to,omitempty" yaml:"to,omitempty"`
	Properties   map[string]Expr `json:"properties,omitempty" yaml:"properties,omitempty"`
	TruthLevel   TruthLevel      `json:"truth_level,omitempty" yaml:"truth_level,omitempty"`
}

// Retraction names the key that lets a later run retract what this run wrote.
type Retraction struct {
	Key *Expr `json:"key" yaml:"key"`
}

// Limits are the pack's own bounds. Each is required and may only lower the
// matching hard cap in limits.go.
type Limits struct {
	MaxRules           int `json:"max_rules" yaml:"max_rules"`
	MaxMatches         int `json:"max_matches" yaml:"max_matches"`
	MaxForEach         int `json:"max_for_each" yaml:"max_for_each"`
	MaxIntents         int `json:"max_intents" yaml:"max_intents"`
	MaxExpressionDepth int `json:"max_expression_depth" yaml:"max_expression_depth"`
	MaxInputFacts      int `json:"max_input_facts" yaml:"max_input_facts"`
}
