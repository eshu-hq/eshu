// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package scannerimage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/workflow/vulnconfig"
)

func validateDiscoveryRequest(request vulnconfig.RunningImageDiscoveryRequest) error {
	if request.Limit < 1 || request.Limit > scannerDiscoveryPageLimit {
		return errors.New("scanner discovery request invalid")
	}
	return validateDiscoveryBoundary(request)
}

func validateDiscoveryBoundary(request vulnconfig.RunningImageDiscoveryRequest) error {
	if request.ScannerCollectorInstanceID == "" || request.DiscoveryPolicyRevision <= 0 ||
		request.ExpectedRolePolicyRevision <= 0 || request.ExpectedDatabaseIdentity == "" {
		return errors.New("scanner discovery request invalid")
	}
	switch request.AuthorizationNamespace {
	case vulnconfig.ScannerAuthorizationLocal:
		if request.TenantID != "" || request.WorkspaceID != "" ||
			request.SubjectClass != "" || request.PolicyRevisionHash != "" ||
			len(request.LocalSourceScopeIDs) == 0 || len(request.LocalSourceScopeIDs) > 1024 {
			return errors.New("scanner local discovery boundary invalid")
		}
	case vulnconfig.ScannerAuthorizationHosted:
		if request.TenantID == "" || request.WorkspaceID == "" ||
			request.SubjectClass == "" || request.PolicyRevisionHash == "" ||
			len(request.LocalSourceScopeIDs) != 0 {
			return errors.New("scanner hosted discovery boundary invalid")
		}
	default:
		return errors.New("scanner discovery authorization namespace invalid")
	}
	return nil
}

// ListAuthorizedRunningImageObservationsPage reads one bounded cursor page of
// authorized running-image candidates plus skip counts for the same span.
func (s *Store) ListAuthorizedRunningImageObservationsPage(
	ctx context.Context,
	request vulnconfig.RunningImageDiscoveryRequest,
	authority InstanceAuthority,
) (vulnconfig.RunningImageDiscoveryPage, error) {
	var page vulnconfig.RunningImageDiscoveryPage
	if s == nil || s.database == nil {
		return page, fmt.Errorf("scanner image discovery requires database")
	}
	if err := validateDiscoveryRequest(request); err != nil {
		return page, err
	}
	if err := authority.Validate(); err != nil {
		return page, err
	}
	if err := authorizeDiscovery(ctx, s.database, request); err != nil {
		return page, err
	}
	cursor, err := s.readDiscoveryCursor(ctx, request)
	if err != nil {
		return page, err
	}
	page.ExpectedCursor = cursor
	upper := cursor.CycleUpperObservationID
	if upper == 0 {
		upper, err = s.readDiscoveryUpper(ctx)
		if err != nil {
			return page, err
		}
	}
	producers := normalizedProducers(authority.EnabledProducers)
	localScopes := request.LocalSourceScopeIDs
	if localScopes == nil {
		localScopes = []string{}
	}
	args := []any{
		request.ScannerCollectorInstanceID,
		string(request.AuthorizationNamespace), request.TenantID, request.WorkspaceID,
		request.SubjectClass, request.PolicyRevisionHash, localScopes,
		cursor.AfterObservationID, cursor.AfterAuthorizationDomain, upper,
		request.ExpectedRolePolicyRevision, request.ExpectedDatabaseIdentity,
		producers, string(authority.RegistryDomainsJSON),
	}
	candidates, err := s.readCandidates(ctx, request.Limit+1, args)
	if err != nil {
		return page, err
	}
	page.Exhausted = len(candidates) <= request.Limit
	if len(candidates) > request.Limit {
		candidates = candidates[:request.Limit]
	}
	page.Candidates = candidates

	skipArgs := args
	if !page.Exhausted {
		last := candidates[len(candidates)-1]
		skipArgs = append(append([]any{}, args...), last.ObservationID, last.AuthorizationDomain)
	}
	tagOnly, unresolvedConfig, err := s.readSkipCounts(ctx, page.Exhausted, skipArgs)
	if err != nil {
		return page, err
	}
	page.SkippedTagOnly = tagOnly
	page.SkippedUnresolvedConfig = unresolvedConfig

	page.NextCursor = cursor
	page.NextCursor.Version++
	if page.Exhausted {
		page.NextCursor.CycleUpperObservationID = 0
		page.NextCursor.AfterObservationID = 0
		page.NextCursor.AfterAuthorizationDomain = ""
	} else {
		last := candidates[len(candidates)-1]
		page.NextCursor.CycleUpperObservationID = upper
		page.NextCursor.AfterObservationID = last.ObservationID
		page.NextCursor.AfterAuthorizationDomain = last.AuthorizationDomain
	}
	return page, nil
}

func (s *Store) readDiscoveryCursor(
	ctx context.Context, request vulnconfig.RunningImageDiscoveryRequest,
) (vulnconfig.RunningImageDiscoveryCursor, error) {
	var cursor vulnconfig.RunningImageDiscoveryCursor
	rows, err := s.database.QueryContext(ctx, scannerDiscoveryCursorQuery,
		request.ScannerCollectorInstanceID, string(request.AuthorizationNamespace),
		request.TenantID, request.WorkspaceID, request.SubjectClass,
		request.PolicyRevisionHash, request.DiscoveryPolicyRevision)
	if err != nil {
		return cursor, fmt.Errorf("scanner discovery cursor: %w", err)
	}
	if rows.Next() {
		err = rows.Scan(&cursor.Version, &cursor.CycleUpperObservationID,
			&cursor.AfterObservationID, &cursor.AfterAuthorizationDomain)
	}
	closeErr := rows.Close()
	if err != nil {
		return cursor, fmt.Errorf("scanner discovery cursor: %w", err)
	}
	if closeErr != nil {
		return cursor, fmt.Errorf("scanner discovery cursor close: %w", closeErr)
	}
	return cursor, nil
}

func (s *Store) readDiscoveryUpper(ctx context.Context) (int64, error) {
	rows, err := s.database.QueryContext(ctx, scannerDiscoveryUpperQuery)
	if err != nil {
		return 0, fmt.Errorf("scanner discovery upper bound: %w", err)
	}
	if !rows.Next() {
		_ = rows.Close()
		return 0, errors.New("scanner discovery upper bound absent")
	}
	var upper int64
	err = rows.Scan(&upper)
	closeErr := rows.Close()
	if err != nil {
		return 0, fmt.Errorf("scanner discovery upper bound: %w", err)
	}
	if closeErr != nil {
		return 0, fmt.Errorf("scanner discovery upper bound close: %w", closeErr)
	}
	return upper, nil
}

func (s *Store) readCandidates(
	ctx context.Context, limit int, args []any,
) ([]vulnconfig.RunningImageObservationCandidate, error) {
	rows, err := s.database.QueryContext(ctx, scannerDiscoveryCandidatesQueryCore(limit), args...)
	if err != nil {
		return nil, fmt.Errorf("scanner discovery candidates: %w", err)
	}
	var out []vulnconfig.RunningImageObservationCandidate
	for rows.Next() {
		var c vulnconfig.RunningImageObservationCandidate
		var producerClass, observationClass, digestKind string
		if err := rows.Scan(&c.ObservationID, &c.ProducerInstanceID,
			&c.SourceScopeID, &c.SourceGenerationID,
			&c.ObjectID, &c.SlotID, &producerClass, &observationClass,
			&c.ObservedRevision, &c.Registry, &c.Repository,
			&c.RuntimeImageReference, &c.RuntimeDigest, &digestKind,
			&c.ManifestDigest, &c.ManifestVerificationID,
			&c.AuthorizationDomain); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("scanner discovery candidate: %w", err)
		}
		c.ProducerClass = vulnconfig.RunningImageProducerClass(producerClass)
		c.ObservationClass = vulnconfig.RunningImageObservationClass(observationClass)
		c.RuntimeDigestKind = vulnconfig.RunningImageDigestKind(digestKind)
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, fmt.Errorf("scanner discovery candidates: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("scanner discovery candidates close: %w", err)
	}
	return out, nil
}

func (s *Store) readSkipCounts(
	ctx context.Context, exhausted bool, args []any,
) (int, int, error) {
	rows, err := s.database.QueryContext(ctx, scannerDiscoverySkipCountsQueryCore(exhausted), args...)
	if err != nil {
		return 0, 0, fmt.Errorf("scanner discovery skip counts: %w", err)
	}
	var tagOnly, unresolved int
	for rows.Next() {
		var class string
		var count int
		if err := rows.Scan(&class, &count); err != nil {
			_ = rows.Close()
			return 0, 0, fmt.Errorf("scanner discovery skip count: %w", err)
		}
		switch class {
		case "tag_only":
			tagOnly = count
		case "unresolved_config":
			unresolved = count
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return 0, 0, fmt.Errorf("scanner discovery skip counts: %w", err)
	}
	if err := rows.Close(); err != nil {
		return 0, 0, fmt.Errorf("scanner discovery skip counts close: %w", err)
	}
	return tagOnly, unresolved, nil
}

func authorizeDiscovery(
	ctx context.Context, q db.Queryer, request vulnconfig.RunningImageDiscoveryRequest,
) error {
	rows, err := q.QueryContext(ctx, scannerDiscoveryAuthorizeQuery,
		request.ExpectedRolePolicyRevision, request.ExpectedDatabaseIdentity)
	if err != nil {
		return fmt.Errorf("authorize scanner discovery: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return errors.New("scanner discovery authorization absent")
	}
	var authorized bool
	if err := rows.Scan(&authorized); err != nil {
		return fmt.Errorf("scanner discovery authorization: %w", err)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("scanner discovery authorization: %w", err)
	}
	if !authorized {
		return errors.New("scanner discovery authorization denied")
	}
	return nil
}

func advanceCursor(
	ctx context.Context, q db.Queryer,
	request vulnconfig.RunningImageDiscoveryRequest,
	expected, next vulnconfig.RunningImageDiscoveryCursor,
) error {
	reqJSON, err := json.Marshal(request)
	if err != nil {
		return fmt.Errorf("encode scanner discovery request: %w", err)
	}
	expJSON, err := json.Marshal(expected)
	if err != nil {
		return fmt.Errorf("encode scanner discovery expected cursor: %w", err)
	}
	nextJSON, err := json.Marshal(next)
	if err != nil {
		return fmt.Errorf("encode scanner discovery next cursor: %w", err)
	}
	rows, err := q.QueryContext(ctx, scannerDiscoveryAdvanceQuery,
		string(reqJSON), string(expJSON), string(nextJSON))
	if err != nil {
		return fmt.Errorf("advance scanner discovery cursor: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return fmt.Errorf("advance scanner discovery cursor: no result")
	}
	var advanced bool
	if err := rows.Scan(&advanced); err != nil {
		return fmt.Errorf("advance scanner discovery cursor: %w", err)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("advance scanner discovery cursor: %w", err)
	}
	if !advanced {
		return ErrCursorAdvanced
	}
	return nil
}
