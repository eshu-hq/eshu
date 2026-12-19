// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"context"
	"log/slog"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/graphmodel"
	pgsupply "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/readmodel"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// ScanningAlertsRequest is one scope generation's scanning alert facts to
// project.
type ScanningAlertsRequest struct {
	ScopeID      string
	GenerationID string
	// Envelopes are the handler's loaded facts. Only Code Scanning and Secret
	// Scanning alert facts of this scope generation are projected.
	Envelopes []facts.Envelope
	// ResolveRepository maps an alert's decoded repository_id and
	// repository_name to the canonical repository:r_<hex> id the read-model
	// queries and scoped repository grants filter on (#12784). The handler
	// passes the same fail-closed resolver it builds for the alert graph. A
	// resolved alert is stored under the canonical id, with the raw provider
	// id kept on provider_repository_id and handed to the store as the
	// superseded alias to clean up; an unresolved or ambiguous alert keeps
	// its raw id. Nil keeps every decoded repository_id unchanged.
	ResolveRepository graphmodel.RepositoryResolver
	// WholeGeneration asserts Envelopes holds every scanning alert fact of
	// the generation (the handler's generation-wide load), not one reducer
	// partition's slice. Completeness is a property of the whole
	// generation, so only a whole-generation projection may derive a
	// proven-complete coverage verdict from the alerts' stamps (#12785);
	// a single-partition projection's verdict is persisted but can never
	// sweep another partition's rows.
	WholeGeneration bool
	// Coverage carries explicit whole-generation coverage verdicts asserted
	// by the caller, keyed over the verdicts aggregated from the alerts'
	// own stamps. Its one current use is the empty-complete generation: a
	// generation with no alert facts carries no stamp to aggregate, so the
	// caller asserts the proven-complete verdict directly and the
	// projection still reaches the store to sweep superseded rows.
	Coverage []pgsupply.ScanningAlertCoverage
}

// ScanningAlertFactKinds are the kinds ProjectScanningAlerts reads.
func ScanningAlertFactKinds() []string {
	return []string{facts.SecurityAlertCodeScanningAlertFactKind, facts.SecurityAlertSecretScanningAlertFactKind}
}

// ProjectScanningAlerts upserts the generation's scanning alerts, and deletes
// on tombstones, into security_scanning_alerts_current, keyed by the
// canonical repository id when req.ResolveRepository resolves one. Rows
// carry metadata only: the Secret Scanning decode is closed-world, so a
// payload carrying any undeclared key (a raw "secret" or "snippet") is
// quarantined whole, and this projector copies named metadata fields one by
// one.
func (p *Projector) ProjectScanningAlerts(ctx context.Context, req ScanningAlertsRequest) (Result, error) {
	if err := p.requireWriter("scanning alert"); err != nil {
		return Result{}, err
	}
	start := p.now()
	var result Result
	write := pgsupply.ScanningAlertWrite{ScopeID: req.ScopeID, GenerationID: req.GenerationID}
	repositories := newRepositoryCanonicalizer(req.ResolveRepository)
	coverage := newCoverageAggregator(req.WholeGeneration)
	for _, env := range ownEnvelopes(req.Envelopes, req.ScopeID, req.GenerationID, ScanningAlertFactKinds()...) {
		var (
			row   pgsupply.ScanningAlert
			stamp coverageStamp
			err   error
		)
		if env.FactKind == facts.SecurityAlertCodeScanningAlertFactKind {
			row, stamp, err = codeScanningRow(env)
		} else {
			row, stamp, err = secretScanningRow(env)
		}
		if err == nil && row.AlertKey == "" {
			err = factdecode.BlankIdentityError(env.FactKind, "provider_alert_id")
		}
		if err == nil && row.RepositoryID == "" {
			err = factdecode.BlankIdentityError(env.FactKind, "repository_id")
		}
		if err != nil {
			if err := result.quarantine(pgsupply.TableSecurityScanningAlerts, env, err); err != nil {
				return Result{}, err
			}
			continue
		}
		repositories.canonicalizeRow(&row)
		coverage.add(row.AlertKind, row.Provider, row.Fence, stamp)
		if env.IsTombstone {
			write.Deletions = append(write.Deletions, pgsupply.ScanningAlertDeletion{Fence: row.Fence, ScanningAlertKey: pgsupply.ScanningAlertKey{
				AlertKind: row.AlertKind, Provider: row.Provider, RepositoryID: row.RepositoryID, AlertKey: row.AlertKey,
			}, SupersededRepositoryID: row.SupersededRepositoryID})
			continue
		}
		write.Alerts = append(write.Alerts, row)
	}
	result.Built = len(write.Alerts) + len(write.Deletions)
	result.Repositories = repositories.counts()
	write.Coverage = coverage.verdicts(req.Coverage, len(result.Quarantined))
	tables := []string{pgsupply.TableSecurityScanningAlerts}
	if result.Built == 0 && !coverageProvesComplete(write.Coverage) {
		// The empty projection normally skips the store. The one exception
		// is an explicit proven-complete whole-generation verdict with zero
		// quarantined facts: it must reach the store so the sweep can
		// remove the superseded rows the empty collection no longer lists.
		p.record(ctx, "scanning_alerts", req.ScopeID, req.GenerationID, tables, result, p.now().Sub(start))
		return result, nil
	}
	written, err := p.Writer.UpsertScanningAlerts(ctx, write)
	if err != nil {
		return Result{}, err
	}
	result.WriteResult = written
	if table := written.Tables[pgsupply.TableSecurityScanningAlerts]; table.Swept > 0 || table.LegacyRetained > 0 {
		slog.InfoContext(ctx, "scanning alert coverage sweep applied",
			log.ScopeID(req.ScopeID), log.GenerationID(req.GenerationID),
			slog.Int64("swept_count", table.Swept),
			slog.Int64("legacy_retained_count", table.LegacyRetained))
	}
	p.record(ctx, "scanning_alerts", req.ScopeID, req.GenerationID, tables, result, p.now().Sub(start))
	return result, nil
}

// alertKey is the provider alert id, else the provider alert number, else
// the collector's stable fact key.
func alertKey(env facts.Envelope, id *string, number *int64) string {
	numberText := ""
	if number != nil {
		numberText = strconv.FormatInt(*number, 10)
	}
	return firstNonBlank(deref(id), numberText, env.StableFactKey)
}

// providerOf is the payload provider, else the envelope's source system.
func providerOf(env facts.Envelope, provider *string) string {
	return firstNonBlank(deref(provider), env.SourceRef.SourceSystem)
}

func codeScanningRow(env facts.Envelope) (pgsupply.ScanningAlert, coverageStamp, error) {
	alert, err := schemadecode.DecodeSecurityAlertCodeScanningAlert(env)
	if err != nil {
		return pgsupply.ScanningAlert{}, coverageStamp{}, err
	}
	created, err := parseOptionalTime(env.FactKind, "created_at", alert.CreatedAt)
	if err != nil {
		return pgsupply.ScanningAlert{}, coverageStamp{}, err
	}
	updated, err := parseOptionalTime(env.FactKind, "updated_at", alert.UpdatedAt)
	if err != nil {
		return pgsupply.ScanningAlert{}, coverageStamp{}, err
	}
	fixed, err := parseOptionalTime(env.FactKind, "fixed_at", alert.FixedAt)
	if err != nil {
		return pgsupply.ScanningAlert{}, coverageStamp{}, err
	}
	dismissed, err := parseOptionalTime(env.FactKind, "dismissed_at", alert.DismissedAt)
	if err != nil {
		return pgsupply.ScanningAlert{}, coverageStamp{}, err
	}
	closed := fixed
	if closed == nil {
		closed = dismissed
	}
	return pgsupply.ScanningAlert{
		Fence: fenceOf(env), AlertKind: pgsupply.AlertKindCodeScanning, Provider: providerOf(env, alert.Provider),
		RepositoryID: firstNonBlank(alert.RepositoryID), AlertKey: alertKey(env, alert.ProviderAlertID, alert.ProviderAlertNumber),
		FactID: env.FactID, ProviderRepositoryID: deref(alert.ProviderRepositoryID), RepositoryName: deref(alert.RepositoryName),
		ProviderAlertID: deref(alert.ProviderAlertID), ProviderAlertNumber: alert.ProviderAlertNumber,
		State: deref(alert.ProviderState), Severity: deref(alert.Severity), RuleID: firstNonBlank(alert.RuleID),
		RuleName: deref(alert.RuleName), RuleSeverity: deref(alert.RuleSeverity), CWEs: alert.CWEs,
		ToolName: deref(alert.ToolName), ToolVersion: deref(alert.ToolVersion), Category: deref(alert.Category),
		DismissedReason: deref(alert.DismissedReason), FilePath: deref(alert.FilePath),
		StartLine: alert.StartLine, EndLine: alert.EndLine, CommitSHA: deref(alert.CommitSHA), Ref: deref(alert.Ref),
		SourceURL: deref(alert.SourceURL), ProviderCreatedAt: created, ProviderUpdatedAt: updated, ClosedAt: closed,
	}, coverageStampOf(env.Payload), nil
}

func secretScanningRow(env facts.Envelope) (pgsupply.ScanningAlert, coverageStamp, error) {
	alert, err := schemadecode.DecodeSecurityAlertSecretScanningAlert(env)
	if err != nil {
		return pgsupply.ScanningAlert{}, coverageStamp{}, err
	}
	created, err := parseOptionalTime(env.FactKind, "created_at", alert.CreatedAt)
	if err != nil {
		return pgsupply.ScanningAlert{}, coverageStamp{}, err
	}
	updated, err := parseOptionalTime(env.FactKind, "updated_at", alert.UpdatedAt)
	if err != nil {
		return pgsupply.ScanningAlert{}, coverageStamp{}, err
	}
	resolved, err := parseOptionalTime(env.FactKind, "resolved_at", alert.ResolvedAt)
	if err != nil {
		return pgsupply.ScanningAlert{}, coverageStamp{}, err
	}
	return pgsupply.ScanningAlert{
		Fence: fenceOf(env), AlertKind: pgsupply.AlertKindSecretScanning, Provider: providerOf(env, alert.Provider),
		RepositoryID: firstNonBlank(alert.RepositoryID), AlertKey: alertKey(env, alert.ProviderAlertID, alert.ProviderAlertNumber),
		FactID: env.FactID, ProviderRepositoryID: deref(alert.ProviderRepositoryID), RepositoryName: deref(alert.RepositoryName),
		ProviderAlertID: deref(alert.ProviderAlertID), ProviderAlertNumber: alert.ProviderAlertNumber,
		State: deref(alert.ProviderState), SecretType: firstNonBlank(alert.SecretType),
		SecretTypeDisplayName: deref(alert.SecretTypeDisplayName), Validity: deref(alert.Validity),
		Resolution: deref(alert.Resolution), PushProtectionBypassed: alert.PushProtectionBypassed,
		PubliclyLeaked: alert.PubliclyLeaked, MultiRepo: alert.MultiRepo, LocationType: deref(alert.LocationType),
		FilePath: deref(alert.FilePath), StartLine: alert.StartLine, EndLine: alert.EndLine,
		CommitSHA: deref(alert.CommitSHA), SourceURL: deref(alert.SourceURL),
		ProviderCreatedAt: created, ProviderUpdatedAt: updated, ClosedAt: resolved,
	}, coverageStampOf(env.Payload), nil
}

// coverageStampOf reads one fact payload's collection-coverage stamp: the
// six optional coverage keys RepositoryAlert already carries, tracked for
// CodeScanningAlert and SecretScanningAlert in eshu-hq/eshu-sdk#136
// (Refs #12785). Until the eshu-sdk release and pin bump land and switch
// these reads to typed struct fields, the stamp is read from the payload
// here (alert rows themselves still come from the typed decode). Under the
// pinned v0.1.0-rc.27 closed-key decode, a secret scanning alert carrying
// any coverage key quarantines and blocks sweeping, so collectors
// (eshu-hq/eshu-collector-security-alerts#38) must not stamp either kind
// until the pin bump is deployed.
func coverageStampOf(payload map[string]any) coverageStamp {
	stamp := coverageStamp{
		state:       strings.TrimSpace(payloadString(payload, "collection_coverage_state")),
		stateFilter: strings.TrimSpace(payloadString(payload, "collection_state_filter")),
		freshness:   strings.TrimSpace(payloadString(payload, "source_freshness")),
		reasons:     payloadStrings(payload, "collection_incomplete_reasons"),
	}
	if truncated, ok := payload["collection_truncated"].(bool); ok {
		stamp.truncated = &truncated
	}
	switch pages := payload["collection_pages_fetched"].(type) {
	case int64:
		stamp.pagesFetched = &pages
	case float64:
		value := int64(pages)
		stamp.pagesFetched = &value
	case int:
		value := int64(pages)
		stamp.pagesFetched = &value
	}
	return stamp
}

// payloadString reads a string payload value, or "" for any other shape.
func payloadString(payload map[string]any, key string) string {
	value, _ := payload[key].(string)
	return value
}

// payloadStrings reads a string-list payload value from its []string or
// JSON-decoded []any shape.
func payloadStrings(payload map[string]any, key string) []string {
	switch values := payload[key].(type) {
	case []string:
		return values
	case []any:
		out := make([]string, 0, len(values))
		for _, value := range values {
			if text, ok := value.(string); ok {
				out = append(out, text)
			}
		}
		return out
	default:
		return nil
	}
}

// coverageStamp is one alert's collection-coverage stamp read via the raw
// payload key names shared with RepositoryAlert (pending eshu-hq/eshu-sdk#136
// typed scanning-alert fields).
type coverageStamp struct {
	state        string
	truncated    *bool
	pagesFetched *int64
	stateFilter  string
	reasons      []string
	freshness    string
}

// coverageAggregator folds one generation's per-alert coverage stamps into
// one verdict per (alert_kind, provider). The fold fails closed: any
// incomplete stamp, truncation, or incomplete reason makes the verdict
// incomplete; complete requires every alert of the group to carry an
// explicit complete stamp; a group with no stamps at all stays unstamped
// (a legacy generation), and a partially stamped group is incomplete
// because the unstamped alerts prove nothing about the window they came
// from.
type coverageAggregator struct {
	whole  bool
	groups map[string]*coverageGroup
}

// coverageGroup accumulates the stamps of one (alert_kind, provider).
type coverageGroup struct {
	verdict           pgsupply.ScanningAlertCoverage
	total             int
	stampedComplete   int
	stampedIncomplete int
	reasons           map[string]bool
}

func newCoverageAggregator(whole bool) *coverageAggregator {
	return &coverageAggregator{whole: whole, groups: map[string]*coverageGroup{}}
}

// add folds one decoded alert's stamp into its group.
func (a *coverageAggregator) add(alertKind, provider string, fence pgsupply.Fence, stamp coverageStamp) {
	key := alertKind + "\x00" + provider
	g, ok := a.groups[key]
	if !ok {
		g = &coverageGroup{
			verdict: pgsupply.ScanningAlertCoverage{Fence: fence, AlertKind: alertKind, Provider: provider, WholeGeneration: a.whole},
			reasons: map[string]bool{},
		}
		a.groups[key] = g
	}
	if fence.After(g.verdict.Fence) {
		g.verdict.Fence = fence
	}
	g.total++
	switch strings.ToLower(stamp.state) {
	case pgsupply.CoverageStateComplete:
		g.stampedComplete++
	case "":
	default:
		// "incomplete" and any stamp outside the vocabulary both fail
		// closed: neither proves a complete collection.
		g.stampedIncomplete++
	}
	if stamp.truncated != nil && *stamp.truncated {
		g.verdict.Truncated = true
	}
	if stamp.pagesFetched != nil && (g.verdict.PagesFetched == nil || *stamp.pagesFetched > *g.verdict.PagesFetched) {
		g.verdict.PagesFetched = stamp.pagesFetched
	}
	g.verdict.StateFilter = firstNonBlank(g.verdict.StateFilter, stamp.stateFilter)
	g.verdict.SourceFreshness = firstNonBlank(g.verdict.SourceFreshness, stamp.freshness)
	for _, reason := range stamp.reasons {
		if reason = strings.TrimSpace(reason); reason != "" {
			g.reasons[reason] = true
		}
	}
}

// verdicts renders the aggregated groups, overlays the caller's explicit
// verdicts, and stamps every entry with the projection's quarantine count
// so the store fails closed when any fact of the generation quarantined.
func (a *coverageAggregator) verdicts(explicit []pgsupply.ScanningAlertCoverage, quarantined int) []pgsupply.ScanningAlertCoverage {
	byKey := make(map[string]pgsupply.ScanningAlertCoverage, len(a.groups)+len(explicit))
	for key, g := range a.groups {
		verdict := g.verdict
		reasons := make([]string, 0, len(g.reasons))
		for reason := range g.reasons {
			reasons = append(reasons, reason)
		}
		sort.Strings(reasons)
		verdict.IncompleteReasons = reasons
		switch {
		case g.stampedIncomplete > 0 || verdict.Truncated || len(reasons) > 0:
			verdict.State = pgsupply.CoverageStateIncomplete
		case g.stampedComplete == g.total:
			verdict.State = pgsupply.CoverageStateComplete
		case g.stampedComplete == 0:
			verdict.State = ""
		default:
			verdict.State = pgsupply.CoverageStateIncomplete
			verdict.IncompleteReasons = append(reasons, "unstamped_alerts_present")
		}
		byKey[key] = verdict
	}
	for _, verdict := range explicit {
		byKey[verdict.AlertKind+"\x00"+verdict.Provider] = verdict
	}
	if len(byKey) == 0 {
		return nil
	}
	keys := make([]string, 0, len(byKey))
	for key := range byKey {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := make([]pgsupply.ScanningAlertCoverage, 0, len(keys))
	for _, key := range keys {
		verdict := byKey[key]
		if quarantined > verdict.QuarantineCount {
			verdict.QuarantineCount = quarantined
		}
		if verdict.QuarantineCount > 0 && verdict.State == pgsupply.CoverageStateComplete {
			verdict.State = pgsupply.CoverageStateIncomplete
			if !slices.Contains(verdict.IncompleteReasons, "quarantined_facts_present") {
				verdict.IncompleteReasons = append(verdict.IncompleteReasons, "quarantined_facts_present")
				sort.Strings(verdict.IncompleteReasons)
			}
		}
		out = append(out, verdict)
	}
	return out
}

// coverageProvesComplete reports whether any verdict is the explicit
// proven-complete, whole-generation, zero-quarantine signal that may sweep
// (mirroring the store's own gate, which re-checks every condition).
func coverageProvesComplete(verdicts []pgsupply.ScanningAlertCoverage) bool {
	for _, v := range verdicts {
		if v.State == pgsupply.CoverageStateComplete && !v.Truncated && len(v.IncompleteReasons) == 0 &&
			v.WholeGeneration && v.QuarantineCount == 0 && v.Provider != "" {
			return true
		}
	}
	return false
}
