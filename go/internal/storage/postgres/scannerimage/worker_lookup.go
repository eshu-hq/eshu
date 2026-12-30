// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package scannerimage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/eshu-hq/eshu/go/internal/workflow/vulnconfig"
)

// LookupTargetRequest carries the workflow.v1-fenced claim identity and live
// scanner registry_domains JSON array needed by authorize_scanner_attempt_v2
// to re-prove core authority without joining collector_instances or workflow_*.
type LookupTargetRequest struct {
	WorkItemID                 string
	ScanScopeID                string
	ScanGenerationID           string
	ScannerCollectorInstanceID string
	RegistryDomainsJSON        []byte
	TenantID                   string
	WorkspaceID                string
	SubjectClass               string
	PolicyRevisionHash         string
	ClaimID                    string
	FencingToken               int64
	OwnerID                    string
}

// Validate checks that every required claim identity and registry_domains input
// is present and well-formed before querying PostgreSQL.
func (r LookupTargetRequest) Validate() error {
	if strings.TrimSpace(r.WorkItemID) == "" ||
		strings.TrimSpace(r.ScanScopeID) == "" ||
		strings.TrimSpace(r.ScanGenerationID) == "" ||
		strings.TrimSpace(r.ScannerCollectorInstanceID) == "" ||
		strings.TrimSpace(r.ClaimID) == "" ||
		r.FencingToken <= 0 ||
		strings.TrimSpace(r.OwnerID) == "" {
		return fmt.Errorf("scanner target lookup requires active claim identity")
	}
	if len(r.RegistryDomainsJSON) == 0 {
		return fmt.Errorf("scanner target lookup requires registry_domains JSON array")
	}
	var domains []json.RawMessage
	if err := json.Unmarshal(r.RegistryDomainsJSON, &domains); err != nil {
		return fmt.Errorf("scanner target lookup registry_domains must be a JSON array: %w", err)
	}
	return nil
}

// AuthorizedTargetResult returns the validated target, pinned binding ID, and
// core-computed authority vector from authorize_scanner_attempt_v2.
type AuthorizedTargetResult struct {
	Target          vulnconfig.ScannerImageTarget
	BindingID       string
	AuthorityVector json.RawMessage
}

// RecordScanResultRequest writes an immutable scanner_image_scan_results
// receipt and marks the attempt completed atomically under live authority proof.
type RecordScanResultRequest struct {
	ResultReceiptID string
	LookupTargetRequest
}

// Validate checks receipt ID and underlying claim identity before querying DB.
func (r RecordScanResultRequest) Validate() error {
	if strings.TrimSpace(r.ResultReceiptID) == "" {
		return fmt.Errorf("scanner scan result requires result_receipt_id")
	}
	return r.LookupTargetRequest.Validate()
}

// LookupAuthorizedTarget resolves and re-proves the canonical running-image
// target pinned to a workflow.v1-fenced claim via authorize_scanner_attempt_v2
// with zero reads of collector_instances or workflow_* tables (#13319).
func (s *Store) LookupAuthorizedTarget(
	ctx context.Context,
	req LookupTargetRequest,
) (AuthorizedTargetResult, error) {
	if s == nil || s.database == nil {
		return AuthorizedTargetResult{}, fmt.Errorf("scanner target lookup requires database")
	}
	if err := req.Validate(); err != nil {
		return AuthorizedTargetResult{}, err
	}
	rows, err := s.database.QueryContext(ctx, scannerAuthorizeAttemptV2Query,
		req.WorkItemID, req.ScanScopeID, req.ScanGenerationID,
		req.ScannerCollectorInstanceID, string(req.RegistryDomainsJSON),
		req.TenantID, req.WorkspaceID, req.SubjectClass,
		req.PolicyRevisionHash, req.ClaimID, req.FencingToken, req.OwnerID)
	if err != nil {
		return AuthorizedTargetResult{}, classifyScannerAuthError("scanner target lookup", err)
	}
	if !rows.Next() {
		iterErr := rows.Err()
		_ = rows.Close()
		if iterErr != nil {
			return AuthorizedTargetResult{}, classifyScannerAuthError("scanner target lookup", iterErr)
		}
		return AuthorizedTargetResult{}, ErrTargetNotAuthorized
	}
	var (
		scanScopeID, scanGenID, bindingID, workItemID string
		claimID, ownerID                              string
		fencingToken                                  int64
		namespace, tenantID, workspaceID              string
		subjectClass, policyHash, authDomain          string
		manifestDigest                                string
		source                                        vulnconfig.ScannerImageSourceBinding
		runtimeDigestKind                             string
		verification                                  sql.NullString
		scannerInstanceID                             string
		domainConfig, authorityVector                 []byte
	)
	scanErr := rows.Scan(
		&scanScopeID, &scanGenID, &bindingID, &workItemID, &claimID,
		&fencingToken, &ownerID, &namespace, &tenantID, &workspaceID,
		&subjectClass, &policyHash, &authDomain, &manifestDigest,
		&source.SourceObservationID, &source.SourceCollectorInstanceID,
		&source.SourceScopeID, &source.SourceGenerationID, &source.Registry,
		&source.Repository, &source.RuntimeDigest, &runtimeDigestKind,
		&source.RuntimeImageReference, &verification,
		&scannerInstanceID, &domainConfig, &authorityVector,
	)
	iterErr := rows.Err()
	closeErr := rows.Close()
	if scanErr != nil {
		return AuthorizedTargetResult{}, fmt.Errorf("scanner target lookup scan: %w", scanErr)
	}
	if iterErr != nil {
		return AuthorizedTargetResult{}, fmt.Errorf("scanner target lookup rows: %w", iterErr)
	}
	if closeErr != nil {
		return AuthorizedTargetResult{}, fmt.Errorf("scanner target lookup close: %w", closeErr)
	}
	if workItemID != req.WorkItemID || scanScopeID != req.ScanScopeID ||
		scanGenID != req.ScanGenerationID || claimID != req.ClaimID ||
		fencingToken != req.FencingToken || ownerID != req.OwnerID ||
		scannerInstanceID != req.ScannerCollectorInstanceID ||
		strings.TrimSpace(bindingID) == "" || len(authorityVector) == 0 {
		return AuthorizedTargetResult{}, ErrTargetNotAuthorized
	}
	source.RuntimeDigestKind = vulnconfig.ScannerRuntimeDigestKind(runtimeDigestKind)
	source.ManifestVerificationID = verification.String
	target := vulnconfig.ScannerImageTarget{
		WorkItemID:             workItemID,
		ScanTargetID:           scanScopeID,
		AuthorizationNamespace: vulnconfig.ScannerAuthorizationNamespace(namespace),
		TenantID:               tenantID,
		WorkspaceID:            workspaceID,
		SubjectClass:           subjectClass,
		PolicyRevisionHash:     policyHash,
		AuthorizationDomain:    authDomain,
		ManifestDigest:         manifestDigest,
		Sources:                []vulnconfig.ScannerImageSourceBinding{source},
		RegistryDomainConfig:   append(json.RawMessage(nil), domainConfig...),
	}
	if err := target.Validate(); err != nil {
		return AuthorizedTargetResult{}, ErrTargetNotAuthorized
	}
	return AuthorizedTargetResult{
		Target:          target,
		BindingID:       bindingID,
		AuthorityVector: append(json.RawMessage(nil), authorityVector...),
	}, nil
}

// RecordScanResult re-proves live authority via authorize_scanner_attempt_v2,
// writes the immutable scanner_image_scan_results receipt, and marks the
// attempt completed atomically with zero workflow_* or collector_instances SQL.
func (s *Store) RecordScanResult(
	ctx context.Context,
	req RecordScanResultRequest,
) (string, error) {
	if s == nil || s.database == nil {
		return "", fmt.Errorf("scanner scan result requires database")
	}
	if err := req.Validate(); err != nil {
		return "", err
	}
	rows, err := s.database.QueryContext(ctx, scannerRecordScanResultV1Query,
		req.ResultReceiptID, req.WorkItemID, req.ScanScopeID,
		req.ScanGenerationID, req.ScannerCollectorInstanceID,
		string(req.RegistryDomainsJSON), req.TenantID, req.WorkspaceID,
		req.SubjectClass, req.PolicyRevisionHash, req.ClaimID,
		req.FencingToken, req.OwnerID)
	if err != nil {
		return "", classifyScannerAuthError("scanner scan result", err)
	}
	if !rows.Next() {
		iterErr := rows.Err()
		_ = rows.Close()
		if iterErr != nil {
			return "", classifyScannerAuthError("scanner scan result", iterErr)
		}
		return "", ErrTargetNotAuthorized
	}
	var receiptID string
	scanErr := rows.Scan(&receiptID)
	iterErr := rows.Err()
	closeErr := rows.Close()
	if scanErr != nil {
		return "", fmt.Errorf("scanner scan result scan: %w", scanErr)
	}
	if iterErr != nil {
		return "", fmt.Errorf("scanner scan result rows: %w", iterErr)
	}
	if closeErr != nil {
		return "", fmt.Errorf("scanner scan result close: %w", closeErr)
	}
	if strings.TrimSpace(receiptID) != req.ResultReceiptID {
		return "", ErrTargetNotAuthorized
	}
	return receiptID, nil
}

func classifyScannerAuthError(op string, err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "28000" {
		return fmt.Errorf("%s: %w", op, ErrTargetNotAuthorized)
	}
	return fmt.Errorf("%s: %w", op, err)
}
