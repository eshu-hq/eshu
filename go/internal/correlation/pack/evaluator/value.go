// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluator

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"math"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
	"github.com/eshu-hq/eshu/go/internal/facts/encode"
)

// env holds the named roots an expression may reference. Values are the plain
// maps, slices, and scalars decoded from fact attributes.
type env map[string]any

func (e env) with(name string, value any) env {
	out := make(env, len(e)+1)
	for k, v := range e {
		out[k] = v
	}
	out[name] = value
	return out
}

// regexCache compiles each pattern once per evaluation. Patterns were already
// proven anchored RE2 by the pack validator.
type regexCache map[string]*regexp.Regexp

func (c regexCache) get(pattern string) (*regexp.Regexp, bool) {
	if re, ok := c[pattern]; ok {
		return re, true
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return nil, false
	}
	c[pattern] = re
	return re, true
}

// resolve walks a dotted reference through nested maps. ok is false when any
// segment is missing, which callers treat as missing evidence.
func resolve(e env, ref string) (any, bool) {
	segments := strings.Split(ref, ".")
	cur, ok := e[segments[0]]
	if !ok {
		return nil, false
	}
	for _, s := range segments[1:] {
		m, isMap := cur.(map[string]any)
		if !isMap {
			return nil, false
		}
		if cur, ok = m[s]; !ok {
			return nil, false
		}
	}
	return cur, true
}

// refStatus classifies a reference for exists: absent is a proven absence (the
// parent object is readable and lacks the key); unreadable means the path runs
// into something that is not an object, or ends in a non-scalar, so presence
// cannot be judged either way.
type refStatus int

const (
	refPresent refStatus = iota
	refAbsent
	refUnreadable
)

func refState(e env, ref string) refStatus {
	segments := strings.Split(ref, ".")
	cur, ok := e[segments[0]]
	if !ok {
		return refAbsent
	}
	for _, s := range segments[1:] {
		m, isMap := cur.(map[string]any)
		if !isMap {
			return refUnreadable
		}
		if cur, ok = m[s]; !ok {
			return refAbsent
		}
	}
	text, isScalar := scalar(cur)
	switch {
	case !isScalar:
		return refUnreadable
	case text == "":
		return refAbsent // an empty string is no evidence, same as evalExpr
	}
	return refPresent
}

// resolveListRef walks a dotted reference for list_empty, distinguishing proven
// absence from an unreadable path (mirroring refState):
//   - refAbsent: the parent object is readable and lacks the key, or the leaf
//     value is nil (proven empty/absent list).
//   - refUnreadable: an intermediate segment is not a map, so the path cannot
//     be read and must fail closed as triUnknown.
//   - refPresent: the leaf value was found and is non-nil (caller checks list).
func resolveListRef(e env, ref string) (any, refStatus) {
	segments := strings.Split(ref, ".")
	cur, ok := e[segments[0]]
	if !ok {
		return nil, refAbsent
	}
	for _, s := range segments[1:] {
		m, isMap := cur.(map[string]any)
		if !isMap {
			return nil, refUnreadable
		}
		if cur, ok = m[s]; !ok {
			return nil, refAbsent
		}
	}
	if cur == nil {
		return nil, refAbsent
	}
	return cur, refPresent
}

// scalar converts a scalar attribute to its string form. Non-scalars, nil, NaN,
// and infinities are not scalars for this purpose and report ok=false.
func scalar(v any) (string, bool) {
	switch x := v.(type) {
	case string:
		return x, true
	case bool:
		return strconv.FormatBool(x), true
	case json.Number:
		return x.String(), true
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return "", false
		}
		return strconv.FormatFloat(x, 'f', -1, 64), true
	case float32:
		return scalar(float64(x))
	case int:
		return strconv.FormatInt(int64(x), 10), true
	case int8:
		return strconv.FormatInt(int64(x), 10), true
	case int16:
		return strconv.FormatInt(int64(x), 10), true
	case int32:
		return strconv.FormatInt(int64(x), 10), true
	case int64:
		return strconv.FormatInt(x, 10), true
	case uint:
		return strconv.FormatUint(uint64(x), 10), true
	case uint8:
		return strconv.FormatUint(uint64(x), 10), true
	case uint16:
		return strconv.FormatUint(uint64(x), 10), true
	case uint32:
		return strconv.FormatUint(uint64(x), 10), true
	case uint64:
		return strconv.FormatUint(x, 10), true
	}
	return "", false
}

// asList returns the elements of a list-valued attribute.
func asList(v any) ([]any, bool) {
	switch x := v.(type) {
	case []any:
		return x, true
	case []map[string]any:
		out := make([]any, len(x))
		for i := range x {
			out[i] = x[i]
		}
		return out, true
	case []string:
		out := make([]any, len(x))
		for i := range x {
			out[i] = x[i]
		}
		return out, true
	}
	return nil, false
}

// evalExpr evaluates an expression to a string. An empty ref or missing result
// is not ok: the evaluator never invents a value. A proven empty literal, and
// coalesce/concat built from those literals, stays ok so Option D port tokens
// can render as "".
func evalExpr(x pack.Expr, e env, rc regexCache) (string, bool) {
	var (
		value string
		ok    bool
	)
	switch {
	case x.Ref != "":
		raw, found := resolve(e, x.Ref)
		if !found {
			return "", false
		}
		value, ok = scalar(raw)
	case x.Literal != nil:
		value, ok = *x.Literal, true
	case len(x.Coalesce) > 0:
		for _, branch := range x.Coalesce {
			if value, ok = evalExpr(branch, e, rc); ok {
				break
			}
		}
	case len(x.Concat) > 0:
		var b strings.Builder
		ok = true
		for _, part := range x.Concat {
			s, found := evalExpr(part, e, rc)
			if !found {
				return "", false
			}
			b.WriteString(s)
		}
		value = b.String()
	case x.JoinList != "":
		value, ok = evalJoinList(e, x.JoinList)
	case x.MapKV != "":
		value, ok = evalMapKV(e, x.MapKV)
	case x.StableID != nil:
		if len(x.StableID.Fields) > 0 {
			fields := make(map[string]any, len(x.StableID.Fields))
			for _, name := range slices.Sorted(maps.Keys(x.StableID.Fields)) {
				s, found := evalExprAllowEmpty(x.StableID.Fields[name], e, rc)
				if !found {
					return "", false
				}
				fields[name] = s
			}
			value, ok = encode.StableID(x.StableID.Namespace, fields), true
		} else {
			parts := make([]string, 0, len(x.StableID.Parts))
			for _, part := range x.StableID.Parts {
				s, found := evalExpr(part, e, rc)
				if !found {
					return "", false
				}
				parts = append(parts, s)
			}
			value, ok = stableID(x.StableID.Namespace, parts), true
		}
	}
	if !ok {
		return "", false
	}
	for _, n := range x.Normalize {
		if value, ok = applyNormalizer(n, value, rc); !ok {
			return "", false
		}
	}
	if value != "" {
		return value, true
	}
	return "", provenEmptyExpr(x)
}

// provenEmptyExpr reports whether an empty evalExpr result is a proven empty
// literal rather than an empty or missing ref.
func provenEmptyExpr(x pack.Expr) bool {
	switch {
	case x.Literal != nil && x.Ref == "" && len(x.Coalesce) == 0 && len(x.Concat) == 0 && x.JoinList == "" && x.MapKV == "" && x.StableID == nil:
		return *x.Literal == ""
	case len(x.Coalesce) > 0:
		for _, branch := range x.Coalesce {
			if provenEmptyExpr(branch) {
				return true
			}
		}
		return false
	case len(x.Concat) > 0:
		for _, part := range x.Concat {
			if !provenEmptyExpr(part) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

// evalExprAllowEmpty is evalExpr that keeps a proven empty string, which
// optional_properties and StableID identity fields need.
func evalExprAllowEmpty(x pack.Expr, e env, rc regexCache) (string, bool) {
	if x.Literal != nil && *x.Literal == "" && x.Ref == "" && len(x.Coalesce) == 0 && len(x.Concat) == 0 && x.JoinList == "" && x.MapKV == "" && x.StableID == nil && len(x.Normalize) == 0 {
		return "", true
	}
	if value, ok := evalExpr(x, e, rc); ok {
		return value, true
	}
	if x.Ref != "" {
		raw, found := resolve(e, x.Ref)
		if !found {
			return "", false
		}
		value, isScalar := scalar(raw)
		if !isScalar {
			return "", false
		}
		for _, n := range x.Normalize {
			var ok bool
			if value, ok = applyNormalizer(n, value, rc); !ok {
				return "", false
			}
		}
		return value, true
	}
	if len(x.Coalesce) > 0 {
		for _, branch := range x.Coalesce {
			if value, ok := evalExprAllowEmpty(branch, e, rc); ok {
				return value, true
			}
		}
	}
	if len(x.Concat) > 0 {
		var b strings.Builder
		for _, part := range x.Concat {
			s, found := evalExprAllowEmpty(part, e, rc)
			if !found {
				return "", false
			}
			b.WriteString(s)
		}
		return b.String(), true
	}
	return "", false
}

// evalPresence is evalExpr with three outcomes for exists. triTrue carries the
// resolved value; triFalse means the evidence is proven absent (missing key,
// empty text, or an empty normalized result); triUnknown means a path was
// unreadable (non-object parent, non-scalar, nil, NaN) or a normalizer could not
// parse a present value. Coalesce is true on its first present branch, unknown
// when no branch is present and any branch was unknown, and false otherwise.
func evalPresence(x pack.Expr, e env, rc regexCache) (string, tri) {
	var value string
	switch {
	case x.Ref != "":
		switch refState(e, x.Ref) {
		case refUnreadable:
			return "", triUnknown
		case refAbsent:
			return "", triFalse
		case refPresent:
			raw, _ := resolve(e, x.Ref)
			value, _ = scalar(raw)
		}
	case x.Literal != nil:
		value = *x.Literal
	case len(x.Coalesce) > 0:
		out := triFalse
		for _, branch := range x.Coalesce {
			v, state := evalPresence(branch, e, rc)
			if state == triTrue {
				value, out = v, triTrue
				break
			}
			if state == triUnknown {
				out = triUnknown
			}
		}
		if out != triTrue {
			return "", out
		}
	case len(x.Concat) > 0:
		var b strings.Builder
		out := triTrue
		for _, part := range x.Concat {
			v, state := evalPresence(part, e, rc)
			b.WriteString(v)
			out = allOf([]tri{out, state})
		}
		if out != triTrue {
			return "", out
		}
		value = b.String()
	case x.JoinList != "":
		v, found := evalJoinList(e, x.JoinList)
		if !found {
			return "", triFalse
		}
		value = v
	case x.MapKV != "":
		v, found := evalMapKV(e, x.MapKV)
		if !found {
			return "", triFalse
		}
		value = v
	case x.StableID != nil:
		if len(x.StableID.Fields) > 0 {
			fields := make(map[string]any, len(x.StableID.Fields))
			out := triTrue
			for _, name := range slices.Sorted(maps.Keys(x.StableID.Fields)) {
				v, state := evalPresence(x.StableID.Fields[name], e, rc)
				fields[name] = v
				out = allOf([]tri{out, state})
			}
			if out != triTrue {
				return "", out
			}
			value = encode.StableID(x.StableID.Namespace, fields)
		} else {
			parts := make([]string, 0, len(x.StableID.Parts))
			out := triTrue
			for _, part := range x.StableID.Parts {
				v, state := evalPresence(part, e, rc)
				parts = append(parts, v)
				out = allOf([]tri{out, state})
			}
			if out != triTrue {
				return "", out
			}
			value = stableID(x.StableID.Namespace, parts)
		}
	}
	if value == "" {
		return "", triFalse
	}
	for _, n := range x.Normalize {
		var ok bool
		if value, ok = applyNormalizer(n, value, rc); !ok {
			return "", triUnknown
		}
	}
	if value == "" {
		return "", triFalse
	}
	return value, triTrue
}

func applyNormalizer(n pack.Normalizer, value string, rc regexCache) (string, bool) {
	switch n.Op {
	case pack.NormTrim:
		return strings.TrimSpace(value), true
	case pack.NormLower:
		return strings.ToLower(value), true
	case pack.NormUpper:
		return strings.ToUpper(value), true
	case pack.NormStripPrefix:
		return strings.TrimPrefix(value, n.Arg), true
	case pack.NormStripSuffix:
		return strings.TrimSuffix(value, n.Arg), true
	case pack.NormARNTail:
		return arnTail(value)
	case pack.NormRegexExtract:
		re, ok := rc.get(n.Pattern)
		if !ok {
			return "", false
		}
		m := re.FindStringSubmatch(value)
		if m == nil || n.Group >= len(m) {
			return "", false
		}
		return m[n.Group], true
	case pack.NormCIDRCanonical:
		return canonicalizeCIDR(value)
	case pack.NormPortToken:
		return normalizePortToken(value)
	}
	return "", false
}

// normalizePortToken folds an integral port representation to the decimal
// token Option D keys SecurityGroupRule identities on. Empty stays empty so
// all-ports rules remain distinct from port 0.
func normalizePortToken(value string) (string, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", true
	}
	if n, err := strconv.ParseInt(value, 10, 64); err == nil {
		return strconv.FormatInt(n, 10), true
	}
	if f, err := strconv.ParseFloat(value, 64); err == nil && f == float64(int64(f)) {
		return strconv.FormatInt(int64(f), 10), true
	}
	return value, true
}

func canonicalizeCIDR(value string) (string, bool) {
	prefix, err := netip.ParsePrefix(strings.TrimSpace(value))
	if err != nil {
		return "", false
	}
	return prefix.Masked().String(), true
}

func evalJoinList(e env, ref string) (string, bool) {
	values, ok := evalJoinListItems(e, ref)
	if !ok {
		return "", false
	}
	return strings.Join(values, ","), true
}

func evalJoinListItems(e env, ref string) ([]string, bool) {
	raw, status := resolveListRef(e, ref)
	if status != refPresent {
		return nil, false
	}
	items, ok := asList(raw)
	if !ok {
		return nil, false
	}
	seen := map[string]struct{}{}
	var values []string
	for _, item := range items {
		text, isScalar := scalar(item)
		if !isScalar {
			continue
		}
		text = strings.TrimSpace(text)
		if text == "" {
			continue
		}
		if _, dup := seen[text]; dup {
			continue
		}
		seen[text] = struct{}{}
		values = append(values, text)
	}
	if len(values) == 0 {
		return nil, false
	}
	slices.Sort(values)
	return values, true
}

func evalMapKV(e env, ref string) (string, bool) {
	pairs, ok := evalMapKVItems(e, ref)
	if !ok {
		return "", false
	}
	return strings.Join(pairs, ","), true
}

func evalMapKVItems(e env, ref string) ([]string, bool) {
	raw, found := resolve(e, ref)
	if !found || raw == nil {
		return nil, false
	}
	var pairs []string
	switch m := raw.(type) {
	case map[string]any:
		for key, value := range m {
			k := strings.TrimSpace(key)
			text, ok := scalar(value)
			if k == "" || !ok {
				continue
			}
			text = strings.TrimSpace(text)
			if text == "" {
				continue
			}
			pairs = append(pairs, k+"="+text)
		}
	case map[string]string:
		for key, value := range m {
			k := strings.TrimSpace(key)
			text := strings.TrimSpace(value)
			if k == "" || text == "" {
				continue
			}
			pairs = append(pairs, k+"="+text)
		}
	default:
		return nil, false
	}
	if len(pairs) == 0 {
		return nil, false
	}
	slices.Sort(pairs)
	pairs = slices.Compact(pairs)
	return pairs, true
}

// arnTail returns the resource name of an ARN: the text after the last '/' when
// the resource has a path, otherwise after the last ':'. A value that is not an
// ARN is not ok rather than passed through.
func arnTail(value string) (string, bool) {
	if !strings.HasPrefix(value, "arn:") || strings.Count(value, ":") < 5 {
		return "", false
	}
	if i := strings.LastIndex(value, "/"); i >= 0 {
		return value[i+1:], true
	}
	return value[strings.LastIndex(value, ":")+1:], true
}

// stableID hashes the namespace and parts with an unambiguous separator.
func stableID(namespace string, parts []string) string {
	h := sha256.New()
	h.Write([]byte(namespace))
	for _, p := range parts {
		// A length prefix keeps ("ab","c") and ("a","bc") distinct.
		h.Write([]byte("\x1f" + strconv.Itoa(len(p)) + ":"))
		h.Write([]byte(p))
	}
	return namespace + ":" + hex.EncodeToString(h.Sum(nil))[:32]
}
