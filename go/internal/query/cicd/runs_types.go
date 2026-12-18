// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cicd

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

const (
	// CapabilityRuns gates GET /api/v0/ci-cd/runs.
	CapabilityRuns = "ci_cd.runs.list"
	// CapabilityDeployments gates GET /api/v0/ci-cd/deployments.
	CapabilityDeployments = "ci_cd.deployments.list"

	readModelDefaultLimit = 50
	readModelMaxLimit     = 200
	readModelCursorVer    = 1
	readModelCursorMaxLen = 4096
)

var errBadReadModelCursor = errors.New("cursor is invalid or does not match query filters; restart paging without it")

// ReadModelSupport returns the capability profile entry shared by the
// migration 497 CI/CD runs and deployments routes.
func ReadModelSupport() querycontract.CapabilitySupport {
	exact := querycontract.TruthLevelExact
	return querycontract.CapabilitySupport{
		LocalLightweightMax:   nil,
		LocalAuthoritativeMax: &exact,
		LocalFullStackMax:     &exact,
		ProductionMax:         &exact,
		RequiredProfile:       querycontract.ProfileLocalAuthoritative,
	}
}

// ReadModelGrant scopes CI/CD current-state queries to caller repository/scope grants.
type ReadModelGrant struct {
	AllScopes            bool
	AllowedRepositoryIDs []string
	AllowedScopeIDs      []string
}

// ReadModelGrantFromAccess converts a RepositoryAccessFilter into a ReadModelGrant.
func ReadModelGrantFromAccess(access querycontract.RepositoryAccessFilter) ReadModelGrant {
	if !access.Scoped() {
		return ReadModelGrant{AllScopes: true}
	}
	return ReadModelGrant{
		AllowedRepositoryIDs: append([]string(nil), access.AllowedRepositoryIDs...),
		AllowedScopeIDs:      append([]string(nil), access.AllowedScopeIDs...),
	}
}

// Empty reports whether a scoped caller holds no grants.
func (g ReadModelGrant) Empty() bool {
	return !g.AllScopes && len(g.AllowedRepositoryIDs) == 0 && len(g.AllowedScopeIDs) == 0
}

// RunMatch holds caller-supplied filter values for cicd_runs_current.
type RunMatch struct {
	RepositoryID string
	WorkflowName string
	CommitSHA    string
	Branch       string
	Environment  string
	Status       string
	Provider     string
	ScopeID      string
}

// RunKeyset is the deterministic cursor key for cicd_runs_current ordered by
// (started_at DESC, scope_id ASC, provider ASC, run_id ASC, run_attempt ASC).
type RunKeyset struct {
	StartedAt  *time.Time
	ScopeID    string
	Provider   string
	RunID      string
	RunAttempt string
}

// RunsFilter bundles filters, grant, cursor, and limit for cicd_runs_current.
type RunsFilter struct {
	Match RunMatch
	Grant ReadModelGrant
	After *RunKeyset
	Limit int
}

// RunRow is one projected cicd_runs_current row.
type RunRow struct {
	ScopeID              string     `json:"scope_id"`
	Provider             string     `json:"provider"`
	RunID                string     `json:"run_id"`
	RunAttempt           string     `json:"run_attempt"`
	FactID               string     `json:"fact_id,omitempty"`
	RunNumber            string     `json:"run_number,omitempty"`
	RepositoryID         string     `json:"repository_id,omitempty"`
	ProviderRepositoryID string     `json:"provider_repository_id,omitempty"`
	WorkflowName         string     `json:"workflow_name,omitempty"`
	WorkflowID           string     `json:"workflow_id,omitempty"`
	WorkflowPath         string     `json:"workflow_path,omitempty"`
	Event                string     `json:"event,omitempty"`
	Status               string     `json:"status,omitempty"`
	Result               string     `json:"result,omitempty"`
	Branch               string     `json:"branch,omitempty"`
	CommitSHA            string     `json:"commit_sha,omitempty"`
	Environment          string     `json:"environment,omitempty"`
	Actor                string     `json:"actor,omitempty"`
	TriggeringActor      string     `json:"triggering_actor,omitempty"`
	URL                  string     `json:"url,omitempty"`
	StartedAt            *time.Time `json:"started_at,omitempty"`
	ProviderUpdatedAt    *time.Time `json:"provider_updated_at,omitempty"`
	ObservedAt           time.Time  `json:"observed_at"`
}

// DeploymentMatch holds caller-supplied filter values for cicd_deployments_current.
type DeploymentMatch struct {
	RepositoryID string
	Environment  string
	CommitSHA    string
	Branch       string
	Status       string
	Provider     string
	ScopeID      string
}

// DeploymentKeyset is the deterministic cursor key for cicd_deployments_current
// ordered by (provider_created_at DESC, scope_id ASC, provider ASC, deployment_id ASC).
type DeploymentKeyset struct {
	ProviderCreatedAt *time.Time
	ScopeID           string
	Provider          string
	DeploymentID      string
}

// DeploymentsFilter bundles filters, grant, cursor, and limit for cicd_deployments_current.
type DeploymentsFilter struct {
	Match DeploymentMatch
	Grant ReadModelGrant
	After *DeploymentKeyset
	Limit int
}

// DeploymentRow is one projected cicd_deployments_current row.
type DeploymentRow struct {
	ScopeID               string     `json:"scope_id"`
	Provider              string     `json:"provider"`
	DeploymentID          string     `json:"deployment_id"`
	FactID                string     `json:"fact_id,omitempty"`
	RepositoryID          string     `json:"repository_id,omitempty"`
	Environment           string     `json:"environment,omitempty"`
	OriginalEnvironment   string     `json:"original_environment,omitempty"`
	CommitSHA             string     `json:"commit_sha,omitempty"`
	Branch                string     `json:"branch,omitempty"`
	Task                  string     `json:"task,omitempty"`
	Status                string     `json:"status,omitempty"`
	StatusID              string     `json:"status_id,omitempty"`
	ProductionEnvironment *bool      `json:"production_environment,omitempty"`
	TransientEnvironment  *bool      `json:"transient_environment,omitempty"`
	EnvironmentURL        string     `json:"environment_url,omitempty"`
	LogURL                string     `json:"log_url,omitempty"`
	ProviderCreatedAt     *time.Time `json:"provider_created_at,omitempty"`
	ProviderUpdatedAt     *time.Time `json:"provider_updated_at,omitempty"`
	ObservedAt            time.Time  `json:"observed_at"`
}

// ReadModelStore serves bounded queries over cicd_runs_current and
// cicd_deployments_current, plus the coverage probe that explains an empty,
// anchored deployments page from cicd_runs_current and active ci.warning facts.
type ReadModelStore interface {
	ListRuns(ctx context.Context, filter RunsFilter) ([]RunRow, error)
	ListDeployments(ctx context.Context, filter DeploymentsFilter) ([]DeploymentRow, error)
	DeploymentCoverage(ctx context.Context, filter DeploymentCoverageFilter) (DeploymentCoverage, error)
}

type runCursorToken struct {
	Version      int    `json:"v"`
	FilterDigest string `json:"f"`
	StartedAt    string `json:"st,omitempty"`
	HasStartedAt bool   `json:"hs,omitempty"`
	ScopeID      string `json:"s"`
	Provider     string `json:"p"`
	RunID        string `json:"r"`
	RunAttempt   string `json:"a"`
}

type deploymentCursorToken struct {
	Version           int    `json:"v"`
	FilterDigest      string `json:"f"`
	ProviderCreatedAt string `json:"ct,omitempty"`
	HasCreatedAt      bool   `json:"hc,omitempty"`
	ScopeID           string `json:"s"`
	Provider          string `json:"p"`
	DeploymentID      string `json:"d"`
}

func runFilterDigest(m RunMatch) string {
	raw, _ := json.Marshal([]string{
		m.RepositoryID, m.WorkflowName, m.CommitSHA, m.Branch,
		m.Environment, m.Status, m.Provider, m.ScopeID,
	})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:12])
}

func deploymentFilterDigest(m DeploymentMatch) string {
	raw, _ := json.Marshal([]string{
		m.RepositoryID, m.Environment, m.CommitSHA, m.Branch,
		m.Status, m.Provider, m.ScopeID,
	})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:12])
}

func encodeRunCursor(m RunMatch, k RunKeyset) (string, error) {
	payload := runCursorToken{
		Version:      readModelCursorVer,
		FilterDigest: runFilterDigest(m),
		ScopeID:      k.ScopeID,
		Provider:     k.Provider,
		RunID:        k.RunID,
		RunAttempt:   k.RunAttempt,
	}
	if k.StartedAt != nil {
		payload.HasStartedAt = true
		payload.StartedAt = k.StartedAt.UTC().Format(time.RFC3339Nano)
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	if len(token) > readModelCursorMaxLen {
		return "", fmt.Errorf("encoded cursor length %d exceeds bound %d", len(token), readModelCursorMaxLen)
	}
	return token, nil
}

func decodeRunCursor(token string, m RunMatch) (*RunKeyset, error) {
	if token == "" || len(token) > readModelCursorMaxLen {
		return nil, errBadReadModelCursor
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(token, "="))
	if err != nil {
		return nil, errBadReadModelCursor
	}
	var c runCursorToken
	if err := decodeStrictReadModelJSON(raw, &c); err != nil {
		return nil, errBadReadModelCursor
	}
	if c.Version != readModelCursorVer || c.ScopeID == "" || c.Provider == "" || c.RunID == "" || c.RunAttempt == "" ||
		c.FilterDigest != runFilterDigest(m) {
		return nil, errBadReadModelCursor
	}
	out := &RunKeyset{
		ScopeID:    c.ScopeID,
		Provider:   c.Provider,
		RunID:      c.RunID,
		RunAttempt: c.RunAttempt,
	}
	if c.HasStartedAt {
		ts, err := time.Parse(time.RFC3339Nano, c.StartedAt)
		if err != nil {
			return nil, errBadReadModelCursor
		}
		utc := ts.UTC()
		out.StartedAt = &utc
	}
	return out, nil
}

func encodeDeploymentCursor(m DeploymentMatch, k DeploymentKeyset) (string, error) {
	payload := deploymentCursorToken{
		Version:      readModelCursorVer,
		FilterDigest: deploymentFilterDigest(m),
		ScopeID:      k.ScopeID,
		Provider:     k.Provider,
		DeploymentID: k.DeploymentID,
	}
	if k.ProviderCreatedAt != nil {
		payload.HasCreatedAt = true
		payload.ProviderCreatedAt = k.ProviderCreatedAt.UTC().Format(time.RFC3339Nano)
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	if len(token) > readModelCursorMaxLen {
		return "", fmt.Errorf("encoded cursor length %d exceeds bound %d", len(token), readModelCursorMaxLen)
	}
	return token, nil
}

func decodeDeploymentCursor(token string, m DeploymentMatch) (*DeploymentKeyset, error) {
	if token == "" || len(token) > readModelCursorMaxLen {
		return nil, errBadReadModelCursor
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(token, "="))
	if err != nil {
		return nil, errBadReadModelCursor
	}
	var c deploymentCursorToken
	if err := decodeStrictReadModelJSON(raw, &c); err != nil {
		return nil, errBadReadModelCursor
	}
	if c.Version != readModelCursorVer || c.ScopeID == "" || c.Provider == "" || c.DeploymentID == "" ||
		c.FilterDigest != deploymentFilterDigest(m) {
		return nil, errBadReadModelCursor
	}
	out := &DeploymentKeyset{
		ScopeID:      c.ScopeID,
		Provider:     c.Provider,
		DeploymentID: c.DeploymentID,
	}
	if c.HasCreatedAt {
		ts, err := time.Parse(time.RFC3339Nano, c.ProviderCreatedAt)
		if err != nil {
			return nil, errBadReadModelCursor
		}
		utc := ts.UTC()
		out.ProviderCreatedAt = &utc
	}
	return out, nil
}

func decodeStrictReadModelJSON(raw []byte, dst any) error {
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errBadReadModelCursor
	}
	return nil
}
