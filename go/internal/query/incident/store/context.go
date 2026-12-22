// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/incident/model"
	incidentsql "github.com/eshu-hq/eshu/go/internal/query/incident/sql"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	supplychain "github.com/eshu-hq/eshu/go/internal/query/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	payloadstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/payload"
)

type incidentContextQueryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

type incidentContextFactRow struct {
	FactID           string
	ScopeID          string
	GenerationID     string
	SourceConfidence string
	SourceURI        string
	SourceRecordID   string
	ObservedAt       time.Time
	SchemaVersion    string
	Payload          map[string]any
}

// PostgresIncidentContextStore reads active PagerDuty incident source facts.
//
// The service-catalog, CI/CD run correlation, and container image identity
// sub-reads behind the runtime evidence arrive as injected ports, not as
// concrete stores: their owning families (service, CI/CD, image) live
// outside this package and the query root cannot be imported back without a
// cycle. The query root's NewPostgresIncidentContextStore forwarder builds
// the production concretes; tests inject doubles or leave the ports nil.
// A nil port fails its read with a required-store error rather than an
// empty result, so a missing wire is loud instead of silently thinning the
// evidence path.
type PostgresIncidentContextStore struct {
	DB      incidentContextQueryer
	reader  db.Queryer
	catalog querycontract.ServiceCatalogCorrelationStore
	cicd    querycontract.CICDRunCorrelationStore
	images  supplychain.ContainerImageIdentityStore
}

// NewStore creates the Postgres incident-context store over db. The
// catalog, CI/CD, and image sub-stores attach with WithCatalog, WithCICD,
// and WithImages; see PostgresIncidentContextStore.
func NewStore(db incidentContextQueryer) PostgresIncidentContextStore {
	return PostgresIncidentContextStore{DB: db}
}

// NewStoreWithReadStore reads incident facts through a guarded query-only
// port. Its injected catalog, CI/CD and image ports must also use readers.
func NewStoreWithReadStore(reader db.Queryer) PostgresIncidentContextStore {
	return PostgresIncidentContextStore{reader: reader}
}

// WithCatalog attaches the service-catalog correlation read behind the
// runtime evidence.
func (s PostgresIncidentContextStore) WithCatalog(catalog querycontract.ServiceCatalogCorrelationStore) PostgresIncidentContextStore {
	s.catalog = catalog
	return s
}

// WithCICD attaches the CI/CD run correlation read behind the runtime
// evidence.
func (s PostgresIncidentContextStore) WithCICD(cicd querycontract.CICDRunCorrelationStore) PostgresIncidentContextStore {
	s.cicd = cicd
	return s
}

// WithImages attaches the container image identity read behind the runtime
// evidence.
func (s PostgresIncidentContextStore) WithImages(images supplychain.ContainerImageIdentityStore) PostgresIncidentContextStore {
	s.images = images
	return s
}

// ReadIncidentContext returns a bounded incident-context snapshot.
func (s PostgresIncidentContextStore) ReadIncidentContext(
	ctx context.Context,
	filter model.IncidentContextFilter,
) (model.IncidentContextSnapshot, error) {
	filter = model.NormalizeFilter(filter)
	if s.DB == nil && s.reader == nil {
		return model.IncidentContextSnapshot{}, fmt.Errorf("incident context database is required")
	}
	if filter.ProviderIncidentID == "" {
		return model.IncidentContextSnapshot{}, fmt.Errorf("provider_incident_id is required")
	}
	if filter.Limit <= 0 || filter.Limit > model.MaxLimit+1 {
		return model.IncidentContextSnapshot{}, fmt.Errorf("limit must be between 1 and %d", model.MaxLimit)
	}
	if filter.Offset < 0 || filter.Offset > model.MaxOffset {
		return model.IncidentContextSnapshot{}, fmt.Errorf("offset must be between 0 and %d", model.MaxOffset)
	}
	if _, err := parseIncidentContextBound(filter.Since); err != nil {
		return model.IncidentContextSnapshot{}, fmt.Errorf("since must be RFC3339: %w", err)
	}
	if _, err := parseIncidentContextBound(filter.Until); err != nil {
		return model.IncidentContextSnapshot{}, fmt.Errorf("until must be RFC3339: %w", err)
	}
	if querycontract.RepositoryAccessFilterFromContext(ctx).Empty() {
		return model.IncidentContextSnapshot{}, model.ErrIncidentContextNotFound // access.go
	}

	stageStarted := time.Now()
	incidentRows, err := s.queryIncidentContextRows(
		ctx,
		incidentsql.ListIncidentsQuery,
		filter.Provider,
		filter.ProviderIncidentID,
		filter.ScopeID,
		incidentContextAnchorProbeLimit,
	)
	recordIncidentContextStage(ctx, "anchor", stageStarted, err)
	if err != nil {
		return model.IncidentContextSnapshot{}, fmt.Errorf("list incident context anchors: %w", err)
	}
	if len(incidentRows) == 0 {
		return model.IncidentContextSnapshot{}, model.ErrIncidentContextNotFound
	}

	// Decode before counting. A row that fails typed decode carries no usable
	// provider_incident_id or source_record_id identity, or an unsupported
	// schema major; either way it is not a rival answer, and counting it as one
	// turns "here is your incident" into a 409 whose candidate list the caller
	// cannot act on (#4830).
	selection := selectIncidentContextAnchor(incidentRows)
	// A dropped row beside surviving anchors is a decode disagreement the
	// authorizer may have resolved differently (#11853). A scoped caller that
	// omitted scope_id gets not-found rather than a possibly foreign
	// survivor; unscoped callers and scope-named reads keep the survivor.
	if anchorDecodeDropFailsScopedRead(
		querycontract.RepositoryAccessFilterFromContext(ctx),
		filter.ScopeID,
		len(incidentRows),
		len(selection.WellFormed),
	) {
		return model.IncidentContextSnapshot{}, model.ErrIncidentContextNotFound
	}
	if selection.Ambiguous {
		return model.IncidentContextSnapshot{}, model.IncidentContextAmbiguousError{
			ProviderIncidentID: filter.ProviderIncidentID,
			Candidates:         incidentContextCandidates(selection.WellFormed),
		}
	}
	if len(selection.WellFormed) == 0 {
		// Every matching row failed to decode, so there is no well-formed
		// incident to answer for. That is indistinguishable from no match.
		return model.IncidentContextSnapshot{}, model.ErrIncidentContextNotFound
	}
	anchorRow, incident := selection.Row, selection.Incident

	stageStarted = time.Now()
	timeline, timelineTruncated, err := s.readIncidentTimeline(ctx, filter, anchorRow)
	recordIncidentContextStage(ctx, "timeline", stageStarted, err)
	if err != nil {
		return model.IncidentContextSnapshot{}, err
	}
	stageStarted = time.Now()
	changes, changesTruncated, err := s.readIncidentChangeCandidates(ctx, filter, incident, anchorRow)
	recordIncidentContextStage(ctx, "changes", stageStarted, err)
	if err != nil {
		return model.IncidentContextSnapshot{}, err
	}
	stageStarted = time.Now()
	routingEvidence, err := s.readIncidentRoutingEvidence(ctx, incident)
	recordIncidentContextStage(ctx, "routing", stageStarted, err)
	if err != nil {
		return model.IncidentContextSnapshot{}, err
	}
	stageStarted = time.Now()
	runtimeEvidence, err := s.readIncidentRuntimeEvidence(ctx, filter, incident)
	recordIncidentContextStage(ctx, "runtime", stageStarted, err)
	if err != nil {
		return model.IncidentContextSnapshot{}, err
	}
	stageStarted = time.Now()
	reviewEvidence, err := s.readIncidentReviewWorkItemEvidence(ctx, runtimeEvidence)
	recordIncidentContextStage(ctx, "review", stageStarted, err)
	if err != nil {
		return model.IncidentContextSnapshot{}, err
	}
	evidencePath := append([]model.IncidentContextEvidenceEdge(nil), routingEvidence...)
	evidencePath = append(evidencePath, runtimeEvidence...)
	evidencePath = append(evidencePath, reviewEvidence...)

	return model.IncidentContextSnapshot{
		Query: model.IncidentContextQuery{
			Provider:           filter.Provider,
			ProviderIncidentID: filter.ProviderIncidentID,
			ScopeID:            filter.ScopeID,
			ServiceID:          querycontract.FirstNonEmpty(filter.ServiceID, incident.Service.ID),
			Since:              filter.Since,
			Until:              filter.Until,
			Limit:              filter.Limit,
			Offset:             filter.Offset,
		},
		Incident:       incident,
		Timeline:       timeline,
		RelatedChanges: changes,
		EvidencePath:   evidencePath,
		// Truncated is the fetched-count truth from the timeline and
		// related-change reads (each derives it from its raw fetched row count,
		// not the decoded count), so a row dropped by typed decode inside the
		// visible window cannot make a truncated page look complete (#4733
		// sibling). The handler no longer re-derives Truncated from len().
		Truncated: timelineTruncated || changesTruncated,
	}, nil
}

// readIncidentTimeline returns the visible timeline window plus a truncation
// flag derived from the RAW fetched row count, never from the decoded count
// (#4733 sibling). filter.Limit is the "+1" lookahead fetch bound the handler
// passes (requested limit + 1); the visible window is the first filter.Limit-1
// fetched rows, decoded (dropping typed-decode failures within it). truncated
// is true when the lookahead row was fetched, so a row that fails decode inside
// the window can never make a truncated timeline report itself complete.
func (s PostgresIncidentContextStore) readIncidentTimeline(
	ctx context.Context,
	filter model.IncidentContextFilter,
	incident incidentContextFactRow,
) ([]model.IncidentContextTimelineEvent, bool, error) {
	if querycontract.RepositoryAccessFilterFromContext(ctx).Empty() {
		return nil, false, nil
	}
	timelineArgs := []any{filter.ProviderIncidentID, incident.ScopeID, incident.GenerationID, filter.Limit}
	timelineQuery := incidentsql.ListTimelineQuery
	if filter.Offset > 0 {
		timelineQuery = incidentsql.ListTimelineOffsetQuery
		timelineArgs = append(timelineArgs, filter.Offset)
	}
	rows, err := s.queryIncidentContextRows(ctx, timelineQuery, timelineArgs...)
	if err != nil {
		return nil, false, fmt.Errorf("list incident timeline: %w", err)
	}
	window, truncated := incidentContextVisibleWindow(rows, filter.Limit)
	events := make([]model.IncidentContextTimelineEvent, 0, len(window))
	for _, row := range window {
		event, ok := decodeIncidentContextTimelineEvent(row)
		if !ok {
			continue
		}
		events = append(events, event)
	}
	sort.SliceStable(events, func(i, j int) bool {
		return events[i].CreatedAt < events[j].CreatedAt
	})
	return events, truncated, nil
}

// incidentContextVisibleWindow splits a fetched row slice into the visible
// window and a truncation flag, mirroring buildWorkItemEvidencePage's #4733
// fix for the incident-context reads. fetchLimit is the SQL "+1" lookahead
// bound; the visible window is the first fetchLimit-1 rows in fetch order, and
// truncated is true when more than that were fetched (the lookahead row is
// present). Both truncation and the window come from the RAW fetched count, so
// a later typed-decode drop inside the window cannot corrupt either.
func incidentContextVisibleWindow(rows []incidentContextFactRow, fetchLimit int) ([]incidentContextFactRow, bool) {
	visibleLimit := fetchLimit - 1
	if visibleLimit < 0 {
		visibleLimit = 0
	}
	if len(rows) > visibleLimit {
		return rows[:visibleLimit], true
	}
	return rows, false
}

// readIncidentChangeCandidates returns the visible related-change window plus a
// truncation flag derived from the RAW fetched row count, matching
// readIncidentTimeline and the #4733 work-item fix. The visible window is the
// first filter.Limit-1 fetched rows; a row inside it that fails typed decode
// (or falls outside the change time window) is dropped, but truncated still
// reflects whether the lookahead row was fetched.
func (s PostgresIncidentContextStore) readIncidentChangeCandidates(
	ctx context.Context,
	filter model.IncidentContextFilter,
	incident model.IncidentContextIncident,
	incidentRow incidentContextFactRow,
) ([]model.IncidentContextChangeCandidate, bool, error) {
	serviceID := querycontract.FirstNonEmpty(filter.ServiceID, incident.Service.ID)
	if serviceID == "" || !changeServiceAllowed(serviceID, incident, querycontract.RepositoryAccessFilterFromContext(ctx)) {
		return nil, false, nil
	}
	since, until := incidentChangeWindow(filter, incident)
	changeArgs := []any{serviceID, incidentRow.ScopeID, incidentRow.GenerationID, incidentContextSQLTime(since), incidentContextSQLTime(until), filter.Limit}
	changeQuery := incidentsql.ListChangeCandidatesQuery
	if filter.Offset > 0 {
		changeQuery = incidentsql.ListChangeCandidatesOffsetQuery
		changeArgs = append(changeArgs, filter.Offset)
	}
	rows, err := s.queryIncidentContextRows(ctx, changeQuery, changeArgs...)
	if err != nil {
		return nil, false, fmt.Errorf("list incident change candidates: %w", err)
	}
	window, truncated := incidentContextVisibleWindow(rows, filter.Limit)
	changes := make([]model.IncidentContextChangeCandidate, 0, len(window))
	for _, row := range window {
		change, ok := decodeIncidentContextChangeCandidate(row)
		if !ok {
			continue
		}
		if incidentChangeInWindow(change, since, until) {
			changes = append(changes, change)
		}
	}
	sort.SliceStable(changes, func(i, j int) bool {
		return changes[i].Timestamp < changes[j].Timestamp
	})
	return changes, truncated, nil
}

func (s PostgresIncidentContextStore) queryIncidentContextRows(
	ctx context.Context,
	query string,
	args ...any,
) ([]incidentContextFactRow, error) {
	rows, err := s.queryer().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []incidentContextFactRow
	for rows.Next() {
		var row incidentContextFactRow
		var payloadBytes []byte
		if err := rows.Scan(
			&row.FactID,
			&row.ScopeID,
			&row.GenerationID,
			&row.SourceConfidence,
			&row.SourceURI,
			&row.SourceRecordID,
			&row.ObservedAt,
			&row.SchemaVersion,
			&payloadBytes,
		); err != nil {
			return nil, err
		}
		payload, err := payloadstore.UnmarshalFactPayload(payloadBytes)
		if err != nil {
			return nil, fmt.Errorf("decode incident context fact: %w", err)
		}
		row.Payload = payload
		out = append(out, row)
	}
	return out, rows.Err()
}

func parseIncidentContextBound(value string) (time.Time, error) {
	if value == "" {
		return time.Time{}, nil
	}
	return time.Parse(time.RFC3339, value)
}

func incidentContextSQLTime(value time.Time) any {
	if value.IsZero() {
		return nil
	}
	return value
}

func incidentChangeWindow(
	filter model.IncidentContextFilter,
	incident model.IncidentContextIncident,
) (time.Time, time.Time) {
	since, _ := parseIncidentContextBound(filter.Since)
	until, _ := parseIncidentContextBound(filter.Until)
	if !since.IsZero() || !until.IsZero() {
		return since, until
	}
	createdAt, _ := time.Parse(time.RFC3339, incident.CreatedAt)
	updatedAt, _ := time.Parse(time.RFC3339, querycontract.FirstNonEmpty(incident.ResolvedAt, incident.UpdatedAt))
	if !createdAt.IsZero() {
		since = createdAt.Add(-1 * time.Hour)
	}
	if !updatedAt.IsZero() {
		until = updatedAt.Add(1 * time.Hour)
	}
	return since, until
}

func incidentChangeInWindow(
	change model.IncidentContextChangeCandidate,
	since time.Time,
	until time.Time,
) bool {
	if since.IsZero() && until.IsZero() {
		return true
	}
	timestamp, err := time.Parse(time.RFC3339, change.Timestamp)
	if err != nil {
		return false
	}
	if !since.IsZero() && timestamp.Before(since) {
		return false
	}
	if !until.IsZero() && timestamp.After(until) {
		return false
	}
	return true
}

// incidentContextAnchorProbeLimit bounds how many matching anchor rows the
// store pulls back before deciding between "one incident", "no incident", and
// "ambiguous".
//
// It used to be 2, which is the smallest number that can tell one row from
// many — correct only while every matched row was a valid answer. Now that the
// anchor decode is typed and can fail, two rows are not enough: one malformed
// row would exhaust the probe and hide the valid incident behind it.
//
// It is not unbounded either. A caller that hits the cap gets a fail-closed
// ambiguous answer rather than a possibly-wrong single one, so the cost of the
// bound is a 409 in a case that already means something is badly wrong with
// stored anchors, not a wrong incident.
const incidentContextAnchorProbeLimit = 8

// incidentContextAnchorSelection is the outcome of choosing among the anchor
// rows that matched a read.
type incidentContextAnchorSelection struct {
	// Row and Incident are the chosen anchor and its already-decoded incident;
	// both are zero unless exactly one anchor was well-formed.
	Row      incidentContextFactRow
	Incident model.IncidentContextIncident
	// WellFormed is every row that decoded, which is what an ambiguous error
	// reports as candidates. A caller cannot disambiguate against a row it
	// cannot read, so a row that failed decode never appears here.
	WellFormed []incidentContextFactRow
	Ambiguous  bool
}

// selectIncidentContextAnchor decides which matched anchor row answers the read.
//
// Ambiguity is a property of well-formed anchors. Two rows that both decode are
// two rival incidents and the caller has to disambiguate with a scope_id. A row
// that does not decode is not a rival, so it neither creates ambiguity nor hides
// the incident behind it.
//
// The probe cap is the one place this cannot be certain. If the query returned
// exactly incidentContextAnchorProbeLimit rows there may be more, so a single
// surviving decode cannot be proven unique and the answer is ambiguous rather
// than a coin flip.
func selectIncidentContextAnchor(rows []incidentContextFactRow) incidentContextAnchorSelection {
	selection := incidentContextAnchorSelection{
		WellFormed: make([]incidentContextFactRow, 0, len(rows)),
	}
	var first model.IncidentContextIncident
	for _, row := range rows {
		incident, ok := decodeIncidentContextIncident(row)
		if !ok {
			continue
		}
		if len(selection.WellFormed) == 0 {
			selection.Row, first = row, incident
		}
		selection.WellFormed = append(selection.WellFormed, row)
	}

	// The query carries a LIMIT of incidentContextAnchorProbeLimit, so a full
	// result set means there may be more rows behind it.
	probeFilled := len(rows) == incidentContextAnchorProbeLimit

	// Exactly one survivor in a filled probe is the unprovable case: another
	// well-formed anchor may sit past the limit, so the one in hand cannot be
	// shown to be unique.
	//
	// ZERO survivors is NOT that case, however full the probe. Nothing readable
	// matched, which is not-found — the answer the sole-row path has always
	// given, and the one docs/public/reference/pagerduty-evidence.md states.
	// Returning ambiguous there hands the caller a 409 saying the incident
	// "matched multiple active provider scopes" with an empty candidate list and
	// an instruction to retry with a scope_id it has no way to obtain.
	if len(selection.WellFormed) > 1 || (probeFilled && len(selection.WellFormed) == 1) {
		return incidentContextAnchorSelection{WellFormed: selection.WellFormed, Ambiguous: true}
	}
	selection.Incident = first
	return selection
}
