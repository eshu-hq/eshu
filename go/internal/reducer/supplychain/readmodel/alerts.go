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
	"github.com/eshu-hq/eshu/go/internal/scope/org/shard"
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
}

// ScanningAlertFactKinds are the kinds ProjectScanningAlerts reads.
func ScanningAlertFactKinds() []string {
	return []string{
		facts.SecurityAlertCodeScanningAlertFactKind,
		facts.SecurityAlertSecretScanningAlertFactKind,
		facts.SecurityAlertScanningCoverageFactKind,
	}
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
		if env.FactKind == facts.SecurityAlertScanningCoverageFactKind {
			cov, err := schemadecode.DecodeSecurityAlertScanningCoverage(env)
			if err != nil {
				if err := result.quarantine(pgsupply.TableSecurityScanningAlerts, env, err); err != nil {
					return Result{}, err
				}
				continue
			}
			if env.IsTombstone {
				continue
			}
			truncated := cov.CollectionTruncated
			coverage.addExplicit(
				strings.TrimSpace(cov.AlertKind),
				strings.TrimSpace(cov.Provider),
				fenceOf(env),
				coverageStampOf(
					cov.SourceFreshness,
					&cov.CollectionCoverageState,
					&truncated,
					cov.CollectionPagesFetched,
					cov.CollectionStateFilter,
					cov.CollectionIncompleteReasons,
				),
			)
			continue
		}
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
	write.Coverage = coverage.verdicts(len(result.Quarantined))
	tables := []string{pgsupply.TableSecurityScanningAlerts}
	if result.Built == 0 && len(write.Coverage) == 0 {
		// Generations with neither scanning alerts nor explicit
		// security_alert.scanning_coverage verdicts fail closed and skip the
		// store: empty envelopes without an explicit coverage fact are
		// indistinguishable from an unconfigured scanner or page-1 failure.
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

// PurgeRetiredScopeScanningAlerts removes security_scanning_alerts_current and
// security_scanning_alert_coverage_current rows for a retired security-alert
// scope under the store's active-generation retirement fence (#9071).
func (p *Projector) PurgeRetiredScopeScanningAlerts(
	ctx context.Context,
	scopeID string,
	generationID string,
) (Result, error) {
	if err := p.requireWriter("scanning alert"); err != nil {
		return Result{}, err
	}
	start := p.now()
	written, err := p.Writer.PurgeRetiredScopeScanningAlerts(ctx, scopeID, generationID, shard.RetirementFreshnessHint)
	if err != nil {
		return Result{}, err
	}
	result := Result{WriteResult: written}
	tables := []string{pgsupply.TableSecurityScanningAlerts}
	if _, hasCov := written.Tables[pgsupply.TableSecurityScanningAlertCoverage]; hasCov {
		tables = append(tables, pgsupply.TableSecurityScanningAlertCoverage)
	}
	if written.Superseded {
		slog.InfoContext(ctx, "retired scope scanning alerts purge skipped",
			log.ScopeID(scopeID), log.GenerationID(generationID),
			slog.String("fence_rejection_reason", "superseded_or_not_retired"))
	} else {
		alertsDeleted := written.Tables[pgsupply.TableSecurityScanningAlerts].Deleted
		coverageDeleted := written.Tables[pgsupply.TableSecurityScanningAlertCoverage].Deleted
		slog.InfoContext(ctx, "retired scope scanning alerts purged",
			log.ScopeID(scopeID), log.GenerationID(generationID),
			slog.Int64("alerts_deleted_count", alertsDeleted),
			slog.Int64("coverage_deleted_count", coverageDeleted))
	}
	p.record(ctx, "scanning_alerts_retirement", scopeID, generationID, tables, result, p.now().Sub(start))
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
		}, coverageStampOf(
			alert.SourceFreshness,
			alert.CollectionCoverageState,
			alert.CollectionTruncated,
			alert.CollectionPagesFetched,
			alert.CollectionStateFilter,
			alert.CollectionIncompleteReasons,
		), nil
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
		}, coverageStampOf(
			alert.SourceFreshness,
			alert.CollectionCoverageState,
			alert.CollectionTruncated,
			alert.CollectionPagesFetched,
			alert.CollectionStateFilter,
			alert.CollectionIncompleteReasons,
		), nil
}

// coverageStampOf copies one decoded scanning alert's typed
// collection-coverage fields (CodeScanningAlert / SecretScanningAlert in
// factschema/v0.1.0-rc.28, #12785) into a coverageStamp for generation-wide
// verdict folding.
func coverageStampOf(
	freshness, state *string,
	truncated *bool,
	pagesFetched *int64,
	stateFilter *string,
	reasons []string,
) coverageStamp {
	return coverageStamp{
		state:        strings.TrimSpace(deref(state)),
		truncated:    truncated,
		pagesFetched: pagesFetched,
		stateFilter:  strings.TrimSpace(deref(stateFilter)),
		reasons:      reasons,
		freshness:    strings.TrimSpace(deref(freshness)),
	}
}

// coverageStamp is one decoded alert's typed collection-coverage stamp
// shared across CodeScanningAlert and SecretScanningAlert.
type coverageStamp struct {
	state        string
	truncated    *bool
	pagesFetched *int64
	stateFilter  string
	reasons      []string
	freshness    string
}

// coverageAggregator folds one generation's per-alert coverage stamps and
// explicit security_alert.scanning_coverage verdicts (#13065) into one
// verdict per (alert_kind, provider). The fold fails closed: any incomplete
// alert or explicit verdict, truncation, or incomplete reason makes the
// verdict incomplete; when alerts are present every alert must carry an
// explicit complete stamp (an unstamped-only alert group with no explicit
// verdict stays unstamped, while mixed stamped/explicit + unstamped alerts
// fail closed with "unstamped_alerts_present"); when zero alerts are present
// an explicit complete verdict proves complete coverage.
type coverageAggregator struct {
	whole  bool
	groups map[string]*coverageGroup
}

// coverageGroup accumulates the stamps and explicit verdicts of one
// (alert_kind, provider).
type coverageGroup struct {
	verdict            pgsupply.ScanningAlertCoverage
	alertTotal         int
	alertComplete      int
	alertIncomplete    int
	explicitComplete   int
	explicitIncomplete int
	reasons            map[string]struct{}
}

func newCoverageAggregator(whole bool) *coverageAggregator {
	return &coverageAggregator{whole: whole, groups: map[string]*coverageGroup{}}
}

func (a *coverageAggregator) groupFor(alertKind, provider string, fence pgsupply.Fence) *coverageGroup {
	key := alertKind + "\x00" + provider
	g, ok := a.groups[key]
	if !ok {
		g = &coverageGroup{
			verdict: pgsupply.ScanningAlertCoverage{Fence: fence, AlertKind: alertKind, Provider: provider, WholeGeneration: a.whole},
			reasons: map[string]struct{}{},
		}
		a.groups[key] = g
	}
	if fence.After(g.verdict.Fence) {
		g.verdict.Fence = fence
	}
	return g
}

func mergeCoverageStamp(g *coverageGroup, stamp coverageStamp) {
	if stamp.truncated != nil && *stamp.truncated {
		g.verdict.Truncated = true
	}
	if stamp.pagesFetched != nil && (g.verdict.PagesFetched == nil || *stamp.pagesFetched > *g.verdict.PagesFetched) {
		g.verdict.PagesFetched = stamp.pagesFetched
	}
	g.verdict.StateFilter = firstNonBlank(g.verdict.StateFilter, stamp.stateFilter)
	if strings.EqualFold(stamp.freshness, "partial") {
		g.verdict.SourceFreshness = "partial"
	} else {
		g.verdict.SourceFreshness = firstNonBlank(g.verdict.SourceFreshness, stamp.freshness)
	}
	for _, reason := range stamp.reasons {
		if reason = strings.TrimSpace(reason); reason != "" {
			g.reasons[reason] = struct{}{}
		}
	}
}

// add folds one decoded alert's stamp into its group.
func (a *coverageAggregator) add(alertKind, provider string, fence pgsupply.Fence, stamp coverageStamp) {
	g := a.groupFor(alertKind, provider, fence)
	g.alertTotal++
	switch strings.ToLower(stamp.state) {
	case pgsupply.CoverageStateComplete:
		g.alertComplete++
	case "":
	default:
		// "incomplete" and any stamp outside the vocabulary both fail
		// closed: neither proves a complete collection.
		g.alertIncomplete++
	}
	mergeCoverageStamp(g, stamp)
}

// addExplicit folds one non-tombstoned security_alert.scanning_coverage fact
// into its (alert_kind, provider) group (#13065).
func (a *coverageAggregator) addExplicit(alertKind, provider string, fence pgsupply.Fence, stamp coverageStamp) {
	g := a.groupFor(alertKind, provider, fence)
	switch strings.ToLower(stamp.state) {
	case pgsupply.CoverageStateComplete:
		g.explicitComplete++
	default:
		g.explicitIncomplete++
	}
	mergeCoverageStamp(g, stamp)
}

// verdicts renders the aggregated groups and stamps every entry with the
// projection's quarantine count so the store fails closed when any fact of
// the generation quarantined.
func (a *coverageAggregator) verdicts(quarantined int) []pgsupply.ScanningAlertCoverage {
	byKey := map[string]pgsupply.ScanningAlertCoverage{}
	for key, g := range a.groups {
		verdict := g.verdict
		reasons := make([]string, 0, len(g.reasons))
		for reason := range g.reasons {
			reasons = append(reasons, reason)
		}
		sort.Strings(reasons)
		verdict.IncompleteReasons = reasons
		switch {
		case g.alertIncomplete > 0 || g.explicitIncomplete > 0 || verdict.Truncated || len(reasons) > 0:
			verdict.State = pgsupply.CoverageStateIncomplete
		case g.alertTotal > 0 && g.alertComplete < g.alertTotal:
			if g.alertComplete == 0 && g.explicitComplete == 0 {
				verdict.State = ""
			} else {
				verdict.State = pgsupply.CoverageStateIncomplete
				verdict.IncompleteReasons = append(reasons, "unstamped_alerts_present")
			}
		default:
			verdict.State = pgsupply.CoverageStateComplete
		}
		byKey[key] = verdict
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
