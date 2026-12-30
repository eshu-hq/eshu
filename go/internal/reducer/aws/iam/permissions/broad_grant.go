// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package permissions

import (
	"sort"
	"strings"

	iamv1 "github.com/eshu-hq/eshu-sdk/factschema/iam/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/iampolicy"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
)

type broadDenyRule struct {
	actions       []string
	notActions    []string
	resources     []string
	notResources  []string
	unconditioned bool
}

type broadGrantKey struct {
	principalUID    string
	accountID       string
	scopeKind       string
	service         string
	resourcePattern string
}

type broadGrantAccum struct {
	key            broadGrantKey
	actions        map[string]struct{}
	tier           string
	allConditioned bool
	conditionKeys  map[string]struct{}
	grantSources   map[string]struct{}
	sourceFactIDs  map[string]struct{}
}

// ExtractIAMBroadGrantRows projects inline and attached_managed
// aws_iam_permission statements into broad/wildcard :IAMWildcardScope and
// :CAN_PERFORM_BROAD edge rows, honoring unconditioned explicit Deny rules.
func ExtractIAMBroadGrantRows(
	scopeID string,
	resourceEnvelopes []facts.Envelope,
	permissionEnvelopes []facts.Envelope,
) ([]map[string]any, []factdecode.QuarantinedFact, error) {
	if len(permissionEnvelopes) == 0 {
		return nil, nil, nil
	}
	index, quarantinedRes, err := cloudjoin.BuildCloudResourceJoinIndex(resourceEnvelopes)
	if err != nil {
		return nil, nil, err
	}

	byPrincipal := make(map[string][]iampolicy.Statement)
	var quarantined []factdecode.QuarantinedFact
	quarantined = append(quarantined, quarantinedRes...)

	for _, env := range permissionEnvelopes {
		if env.FactKind != cloud.AWSIAMPermissionFactKind || env.IsTombstone {
			continue
		}
		permission, decErr := schemadecode.DecodeAWSIAMPermission(env)
		if decErr != nil {
			q, ok, fatal := factdecode.PartitionDecodeFailures(env, decErr)
			if fatal != nil {
				return nil, nil, fatal
			}
			if ok {
				quarantined = append(quarantined, q)
			}
			continue
		}
		if !iamCanPerformIdentityPolicySource(permission.PolicySource) || permission.PrincipalARN == "" {
			continue
		}
		principalUID, ok := index.ByARN[permission.PrincipalARN]
		if !ok {
			continue
		}
		byPrincipal[principalUID] = append(byPrincipal[principalUID], iampolicy.Statement{
			FactID:     env.FactID,
			Permission: permission,
		})
	}

	accum := make(map[broadGrantKey]*broadGrantAccum)
	principalUIDs := make([]string, 0, len(byPrincipal))
	for uid := range byPrincipal {
		principalUIDs = append(principalUIDs, uid)
	}
	sort.Strings(principalUIDs)

	for _, principalUID := range principalUIDs {
		stmts := byPrincipal[principalUID]
		denies := collectBroadDenies(stmts)
		for _, stmt := range stmts {
			if !strings.EqualFold(strings.TrimSpace(stmt.Permission.Effect), iampolicy.EffectAllow) {
				continue
			}
			extractBroadEntriesFromAllow(principalUID, stmt, denies, accum)
		}
	}

	if len(accum) == 0 {
		return nil, quarantined, nil
	}

	keys := make([]broadGrantKey, 0, len(accum))
	for k := range accum {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		return broadGrantKeyLess(keys[i], keys[j])
	})

	rows := make([]map[string]any, 0, len(keys))
	for _, key := range keys {
		acc := accum[key]
		scopeUID := facts.StableID("IAMWildcardScope", map[string]any{
			"scope_id":         scopeID,
			"account_id":       key.accountID,
			"scope_kind":       key.scopeKind,
			"service":          key.service,
			"resource_pattern": key.resourcePattern,
		})
		actions := setToSortedSlice(acc.actions)
		condKeys := []string{}
		if acc.allConditioned {
			condKeys = setToSortedSlice(acc.conditionKeys)
		}
		rows = append(rows, map[string]any{
			"uid":              scopeUID,
			"id":               scopeUID,
			"account_id":       key.accountID,
			"scope_kind":       key.scopeKind,
			"service":          key.service,
			"resource_pattern": key.resourcePattern,
			"principal_uid":    key.principalUID,
			"actions":          actions,
			"action_count":     len(actions),
			"wildcard_tier":    acc.tier,
			"conditioned":      acc.allConditioned,
			"condition_keys":   condKeys,
			"grant_sources":    setToSortedSlice(acc.grantSources),
			"evaluation_scope": broadGrantEvalScope,
			"confidence_tier":  broadGrantConfidenceTier,
			"resolution_mode":  broadGrantResolutionMode,
			"source_fact_ids":  setToSortedSlice(acc.sourceFactIDs),
		})
	}
	return rows, quarantined, nil
}

func collectBroadDenies(stmts []iampolicy.Statement) []broadDenyRule {
	var denies []broadDenyRule
	for _, stmt := range stmts {
		p := stmt.Permission
		if !strings.EqualFold(strings.TrimSpace(p.Effect), iampolicy.EffectDeny) {
			continue
		}
		if payloadcore.DerefBool(p.HasConditions) || len(p.ConditionKeys) > 0 {
			continue
		}
		denies = append(denies, broadDenyRule{
			actions:       normalizeBroadStrings(p.Actions, true),
			notActions:    normalizeBroadStrings(p.NotActions, true),
			resources:     normalizeBroadStrings(p.Resources, false),
			notResources:  normalizeBroadStrings(p.NotResources, false),
			unconditioned: true,
		})
	}
	return denies
}

func extractBroadEntriesFromAllow(
	principalUID string,
	stmt iampolicy.Statement,
	denies []broadDenyRule,
	accum map[broadGrantKey]*broadGrantAccum,
) {
	p := stmt.Permission
	accountID := strings.TrimSpace(p.AccountID)
	conditioned := payloadcore.DerefBool(p.HasConditions) || len(p.ConditionKeys) > 0
	resources := normalizeBroadStrings(p.Resources, false)
	if len(resources) == 0 && payloadcore.DerefBool(p.IsWildcardResource) {
		resources = []string{"*"}
	}

	if len(p.NotActions) > 0 {
		notActions := normalizeBroadStrings(p.NotActions, true)
		resTargets := resources
		if len(p.NotResources) > 0 {
			resTargets = normalizeBroadStrings(p.NotResources, false)
		}
		for _, resPat := range resTargets {
			if isBroadDenied("*", resPat, denies) {
				continue
			}
			for _, na := range notActions {
				addBroadAccum(accum, broadGrantKey{
					principalUID:    principalUID,
					accountID:       accountID,
					scopeKind:       scopeKindNotAction,
					service:         "*",
					resourcePattern: resPat,
				}, "not_action:"+na, wildcardTierNegatedSelector, conditioned, p, stmt.FactID)
			}
		}
		return
	}

	actions := normalizeBroadStrings(p.Actions, true)
	if len(actions) == 0 && payloadcore.DerefBool(p.IsWildcardAction) {
		actions = []string{"*"}
	}

	if len(p.NotResources) > 0 {
		for _, notResPat := range normalizeBroadStrings(p.NotResources, false) {
			for _, action := range actions {
				if isBroadDenied(action, "*", denies) {
					continue
				}
				svc := actionServicePrefix(action)
				addBroadAccum(accum, broadGrantKey{
					principalUID:    principalUID,
					accountID:       accountID,
					scopeKind:       scopeKindNotResource,
					service:         svc,
					resourcePattern: notResPat,
				}, action, wildcardTierNegatedSelector, conditioned, p, stmt.FactID)
			}
		}
		return
	}

	for _, action := range actions {
		for _, resPat := range resources {
			scopeKind, service, tier, ok := classifyBroadPair(action, resPat)
			if !ok || isBroadDenied(action, resPat, denies) {
				continue
			}
			addBroadAccum(accum, broadGrantKey{
				principalUID:    principalUID,
				accountID:       accountID,
				scopeKind:       scopeKind,
				service:         service,
				resourcePattern: resPat,
			}, action, tier, conditioned, p, stmt.FactID)
		}
	}
}

func classifyBroadPair(action, resPat string) (scopeKind, service, tier string, broad bool) {
	act := strings.ToLower(strings.TrimSpace(action))
	res := strings.TrimSpace(resPat)
	if act == "" || res == "" {
		return "", "", "", false
	}
	if act == "*" || act == "*:*" {
		return scopeKindAdminWildcard, "*", wildcardTierFullAdmin, true
	}
	actionWild := strings.ContainsAny(act, "*?")
	resourceWild := res == "*" || strings.ContainsAny(res, "*?")
	if !actionWild && !resourceWild {
		return "", "", "", false
	}
	svc := actionServicePrefix(act)
	if actionWild {
		if svc == "*" {
			return scopeKindAdminWildcard, "*", wildcardTierFullAdmin, true
		}
		if act == svc+":*" {
			return scopeKindServiceWildcard, svc, wildcardTierServiceFull, true
		}
		return scopeKindServiceWildcard, svc, wildcardTierActionWildcard, true
	}
	return scopeKindResourceWildcard, svc, wildcardTierResourceWildcard, true
}

func isBroadDenied(action, resourcePattern string, denies []broadDenyRule) bool {
	for _, deny := range denies {
		if !denyMatchesResource(deny, resourcePattern) {
			continue
		}
		if denyMatchesAction(deny, action) {
			return true
		}
	}
	return false
}

func denyMatchesAction(deny broadDenyRule, action string) bool {
	for _, da := range deny.actions {
		if da == "*" || da == "*:*" || da == action {
			return true
		}
		if iampolicy.GlobMatch(da, action) {
			return true
		}
	}
	if len(deny.notActions) > 0 && action != "*" && action != "*:*" {
		excluded := false
		for _, na := range deny.notActions {
			if na == action || iampolicy.GlobMatch(na, action) || iampolicy.GlobMatch(action, na) {
				excluded = true
				break
			}
		}
		if !excluded {
			return true
		}
	}
	return false
}

func denyMatchesResource(deny broadDenyRule, resourcePattern string) bool {
	for _, dr := range deny.resources {
		if dr == "*" || dr == resourcePattern || iampolicy.GlobMatch(dr, resourcePattern) {
			return true
		}
	}
	if len(deny.notResources) > 0 && resourcePattern != "*" {
		excluded := false
		for _, nr := range deny.notResources {
			if nr == "*" || nr == resourcePattern || iampolicy.GlobMatch(nr, resourcePattern) || iampolicy.GlobMatch(resourcePattern, nr) {
				excluded = true
				break
			}
		}
		if !excluded {
			return true
		}
	}
	return false
}

func addBroadAccum(
	accum map[broadGrantKey]*broadGrantAccum,
	key broadGrantKey,
	action string,
	tier string,
	conditioned bool,
	perm iamv1.Permission,
	factID string,
) {
	acc, exists := accum[key]
	if !exists {
		acc = &broadGrantAccum{
			key:            key,
			actions:        make(map[string]struct{}),
			tier:           tier,
			allConditioned: conditioned,
			conditionKeys:  make(map[string]struct{}),
			grantSources:   make(map[string]struct{}),
			sourceFactIDs:  make(map[string]struct{}),
		}
		accum[key] = acc
	}
	acc.actions[action] = struct{}{}
	acc.tier = pickStrongerTier(acc.tier, tier)
	if !conditioned {
		acc.allConditioned = false
	}
	for _, ck := range perm.ConditionKeys {
		if trimmed := strings.TrimSpace(ck); trimmed != "" {
			acc.conditionKeys[trimmed] = struct{}{}
		}
	}
	if src := strings.TrimSpace(perm.PolicySource); src != "" {
		acc.grantSources[src] = struct{}{}
	}
	if factID != "" {
		acc.sourceFactIDs[factID] = struct{}{}
	}
}

func pickStrongerTier(existing, candidate string) string {
	rank := map[string]int{
		wildcardTierFullAdmin:        5,
		wildcardTierServiceFull:      4,
		wildcardTierActionWildcard:   3,
		wildcardTierResourceWildcard: 2,
		wildcardTierNegatedSelector:  1,
	}
	if rank[candidate] > rank[existing] {
		return candidate
	}
	return existing
}

func actionServicePrefix(action string) string {
	lower := strings.ToLower(strings.TrimSpace(action))
	if lower == "*" || lower == "*:*" {
		return "*"
	}
	if idx := strings.IndexByte(lower, ':'); idx > 0 {
		return lower[:idx]
	}
	return lower
}
