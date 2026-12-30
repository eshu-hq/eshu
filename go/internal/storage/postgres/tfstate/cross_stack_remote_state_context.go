// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"
	"strings"

	tfstatecloud "github.com/eshu-hq/eshu/go/internal/contract/cloud/tfstate"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	coretfstate "github.com/eshu-hq/eshu/go/internal/tfstate"
	tfstatebackend "github.com/eshu-hq/eshu/go/internal/tfstate/resolver"
)

type stateSnapshotScopeContext struct {
	bucket                  string
	stateKey                string
	account                 string
	environment             string
	accountFromInstanceHint bool
	envFromInstanceHint     bool
}

type unredactedRemoteStateCoords struct {
	bucket   string
	stateKey string
}

func appendUnredactedKeyFallbackRequests(
	dst map[int]tfstatebackend.StateKeyRequest,
	scopeKeys map[string]tfstatebackend.BackendLocatorKey,
	resolutions map[tfstatebackend.BackendLocatorKey]tfstatebackend.BackendCommitResolution,
	unredactedCoords map[int]unredactedRemoteStateCoords,
	reads []tfstatecloud.RemoteStateReadEvidence,
) {
	if len(unredactedCoords) == 0 {
		return
	}
	for idx, coords := range unredactedCoords {
		if idx < 0 || idx >= len(reads) {
			continue
		}
		rr := reads[idx]
		if rr.Ambiguous || strings.TrimSpace(rr.TargetBackendUID) != "" {
			continue
		}
		var consumerRepoID string
		if bKey, ok := scopeKeys[rr.StateScopeID]; ok {
			if res, ok := resolutions[bKey]; ok && res.Err == nil {
				consumerRepoID = strings.TrimSpace(res.Anchor.RepoID)
			}
		}
		dst[idx] = tfstatebackend.StateKeyRequest{
			Key:            tfstatebackend.BackendStateKey{BackendKind: string(coretfstate.BackendS3), StateKey: coords.stateKey},
			Bucket:         coords.bucket,
			BucketExact:    true,
			ConsumerRepoID: consumerRepoID,
		}
	}
}

// scopeHasUsableConfigAnchor reports whether scopeID already resolves to a
// config repo commit HCL enrichment can load from.
func scopeHasUsableConfigAnchor(
	scopeKeys map[string]tfstatebackend.BackendLocatorKey,
	resolutions map[tfstatebackend.BackendLocatorKey]tfstatebackend.BackendCommitResolution,
	scopeID string,
) bool {
	bKey, ok := scopeKeys[scopeID]
	if !ok {
		return false
	}
	res, ok := resolutions[bKey]
	if !ok || res.Err != nil {
		return false
	}
	return strings.TrimSpace(res.Anchor.ScopeID) != "" && strings.TrimSpace(res.Anchor.CommitID) != ""
}

// recoverUnresolvedReaderScopesViaStateKeys resolves the owning config repo
// commit for redacted (or unresolved unredacted) remote-state readers whose
// state scope has no usable config-commit anchor: the scope id carried no
// parseable locator, the exact locator found no owner (the reader's own
// backend bucket used an interpolated expression resolved via *.tfvars or
// Terragrunt inputs), or the resolution is otherwise missing or ambiguous
// (#13585 Wave 1A). Recovery runs the state-key owner rule over the reader
// scope's own live (bucket, key) from ingestion_scopes, so HCL enrichment is
// decoupled from the exact-locator anchor. A scope recovered this way gets a
// synthesized locator key from its live bucket+key so the caller's
// pending-by-commit grouping sees it.
func (s CrossStackStore) recoverUnresolvedReaderScopesViaStateKeys(
	ctx context.Context,
	scopeKeys map[string]tfstatebackend.BackendLocatorKey,
	resolutions map[tfstatebackend.BackendLocatorKey]tfstatebackend.BackendCommitResolution,
	scopeContexts map[string]stateSnapshotScopeContext,
	unredactedCoords map[int]unredactedRemoteStateCoords,
	reads []tfstatecloud.RemoteStateReadEvidence,
) error {
	if s.BackendResolver == nil {
		return nil
	}
	var unresolvedReaderScopes []string
	unresolvedScopeSet := make(map[string]struct{})
	for i, rr := range reads {
		isRedacted := rr.BackendKind == "" || rr.LocatorHash == ""
		_, isUnresolvedUnredacted := unredactedCoords[i]
		isUnresolvedUnredacted = isUnresolvedUnredacted && !rr.Ambiguous && strings.TrimSpace(rr.TargetBackendUID) == ""
		if !isRedacted && !isUnresolvedUnredacted {
			continue
		}
		if strings.TrimSpace(rr.StateScopeID) == "" || scopeHasUsableConfigAnchor(scopeKeys, resolutions, rr.StateScopeID) {
			continue
		}
		if _, seen := unresolvedScopeSet[rr.StateScopeID]; !seen {
			unresolvedScopeSet[rr.StateScopeID] = struct{}{}
			unresolvedReaderScopes = append(unresolvedReaderScopes, rr.StateScopeID)
		}
	}
	if len(unresolvedReaderScopes) == 0 {
		return nil
	}

	sort.Strings(unresolvedReaderScopes)
	loaded, err := s.loadStateScopeContexts(ctx, unresolvedReaderScopes)
	if err != nil {
		return fmt.Errorf("load reader state scope contexts for HCL fallback: %w", err)
	}
	var ownerReqs []tfstatebackend.StateKeyRequest
	reqScopeByReq := make(map[tfstatebackend.StateKeyRequest]string)
	for sc, scCtx := range loaded {
		scopeContexts[sc] = scCtx
		if scCtx.bucket == "" || scCtx.stateKey == "" {
			continue
		}
		req := tfstatebackend.StateKeyRequest{
			Key:               tfstatebackend.BackendStateKey{BackendKind: string(coretfstate.BackendS3), StateKey: scCtx.stateKey},
			Bucket:            scCtx.bucket,
			BucketExact:       true,
			ReaderBucket:      scCtx.bucket,
			ReaderAccount:     scCtx.account,
			ReaderEnvironment: scCtx.environment,
		}
		ownerReqs = append(ownerReqs, req)
		reqScopeByReq[req] = sc
	}
	if len(ownerReqs) == 0 {
		return nil
	}
	ownerRes, err := s.BackendResolver.ResolveStateKeyOwners(ctx, ownerReqs)
	if err != nil {
		return fmt.Errorf("resolve reader state scope owner via state keys: %w", err)
	}
	for req, sc := range reqScopeByReq {
		res := ownerRes[req]
		if res.Err != nil {
			continue
		}
		bKey, ok := scopeKeys[sc]
		if !ok {
			if scopeKeys == nil || resolutions == nil {
				continue
			}
			hash := remoteStateLocatorHash(
				string(coretfstate.BackendS3),
				map[string]any{"bucket": req.Bucket, "key": req.Key.StateKey},
			)
			if hash == "" {
				continue
			}
			bKey = tfstatebackend.BackendLocatorKey{BackendKind: string(coretfstate.BackendS3), LocatorHash: hash}
			scopeKeys[sc] = bKey
		}
		resolutions[bKey] = tfstatebackend.BackendCommitResolution{Anchor: res.Anchor}
	}
	return nil
}

func (s CrossStackStore) loadStateScopeContexts(
	ctx context.Context,
	scopeIDs []string,
) (map[string]stateSnapshotScopeContext, error) {
	out := make(map[string]stateSnapshotScopeContext, len(scopeIDs))
	if s.DB == nil || len(scopeIDs) == 0 {
		return out, nil
	}
	rows, err := s.DB.QueryContext(
		db.WithQuerySummary(ctx, "tfstate_cross_stack_scope_context"),
		listStateSnapshotScopeContextSQL,
		array.StringArray(scopeIDs),
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var scopeID, sourceKey, partitionKey string
		var rawPayload []byte
		if scanErr := rows.Scan(&scopeID, &sourceKey, &partitionKey, &rawPayload); scanErr != nil {
			return nil, fmt.Errorf("scan state snapshot scope context: %w", scanErr)
		}
		scopeID = strings.TrimSpace(scopeID)
		if scopeID == "" {
			continue
		}
		scCtx := parseStateSnapshotScopeContext(sourceKey, partitionKey, rawPayload)
		if scCtx.accountFromInstanceHint || scCtx.envFromInstanceHint {
			s.logger().DebugContext(ctx, "tfstate scope context derived from collector instance_id",
				slog.String("scope_id", scopeID),
				slog.Bool("account_from_instance_id", scCtx.accountFromInstanceHint),
				slog.Bool("environment_from_instance_id", scCtx.envFromInstanceHint),
			)
		}
		out[scopeID] = scCtx
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func parseStateSnapshotScopeContext(sourceKey, partitionKey string, rawPayload []byte) stateSnapshotScopeContext {
	var payload map[string]any
	switch strings.TrimSpace(string(rawPayload)) {
	case "", "{}", "null":
	default:
		_ = json.Unmarshal(rawPayload, &payload)
	}

	vars := make(map[string]string)
	collectMap := func(m map[string]any) {
		for _, k := range []string{
			"aws_account_id", "account_id", "account", "environment", "env",
			"stage", "workspace", "aws_profile", "profile", "bucket",
			"locator", "source_uri", "key", "state_key",
			"collector_instance_id", "instance_id",
		} {
			if val := strings.TrimSpace(CoerceJSONString(m[k])); val != "" {
				if _, exists := vars[k]; !exists {
					vars[k] = val
				}
			}
		}
	}
	if len(payload) > 0 {
		collectMap(payload)
		if meta, ok := payload["metadata"].(map[string]any); ok {
			collectMap(meta)
		}
	}

	locator := strings.TrimSpace(sourceKey)
	if coretfstate.ParseS3BucketFromLocator(locator) == "" {
		for _, candidate := range []string{vars["locator"], vars["source_uri"], partitionKey} {
			if coretfstate.ParseS3BucketFromLocator(candidate) != "" {
				locator = strings.TrimSpace(candidate)
				break
			}
		}
	}

	bucket := strings.TrimSpace(vars["bucket"])
	stateKey := strings.TrimSpace(vars["key"])
	if stateKey == "" {
		stateKey = strings.TrimSpace(vars["state_key"])
	}
	if rest, ok := strings.CutPrefix(locator, "s3://"); ok {
		b, k, hasSlash := strings.Cut(rest, "/")
		if bucket == "" {
			bucket = strings.TrimSpace(b)
		}
		if stateKey == "" && hasSlash {
			stateKey = strings.TrimSpace(k)
		}
	}

	baseAccount, baseEnv := coretfstate.ExtractScopeContext(bucket, locator, partitionKey, vars)
	account, env := coretfstate.ApplyCollectorInstanceHints(
		baseAccount,
		baseEnv,
		vars["collector_instance_id"],
		vars["instance_id"],
	)
	return stateSnapshotScopeContext{
		bucket:                  bucket,
		stateKey:                stateKey,
		account:                 account,
		environment:             env,
		accountFromInstanceHint: account != baseAccount,
		envFromInstanceHint:     env != baseEnv,
	}
}

func lookupHCLRemoteStateLocator(
	locatorsByAddr map[string]hclRemoteStateLocator,
	addr string,
) (hclRemoteStateLocator, bool) {
	if cand, ok := locatorsByAddr[addr]; ok {
		return cand, true
	}
	normalized, ok := normalizeHCLRemoteStateAddress(addr)
	if !ok || normalized == "" || normalized == addr {
		return hclRemoteStateLocator{}, false
	}
	cand, found := locatorsByAddr[normalized]
	return cand, found
}

// normalizeHCLRemoteStateAddress strips per-instance "[...]" index suffixes
// from both leading module segments and the trailing data.terraform_remote_state
// resource address (e.g. `module.app[0].data.terraform_remote_state.net["prod"]`
// -> `module.app.data.terraform_remote_state.net`). Unbalanced or unterminated
// brackets or quotes fail closed and return ("", false).
func normalizeHCLRemoteStateAddress(addr string) (string, bool) {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return "", false
	}
	var out strings.Builder
	out.Grow(len(addr))
	depth := 0
	inQuotes := false
	for i := 0; i < len(addr); i++ {
		c := addr[i]
		switch {
		case c == '"' && depth > 0:
			inQuotes = !inQuotes
		case inQuotes:
			// Literal characters inside a quoted index key (e.g. ["a.b[0]"]).
		case c == '[':
			if depth == 0 && out.Len() == 0 {
				return "", false
			}
			depth++
		case c == ']':
			depth--
			if depth < 0 {
				return "", false
			}
		case depth == 0:
			out.WriteByte(c)
		}
	}
	if inQuotes || depth != 0 {
		return "", false
	}
	return out.String(), true
}

// remoteStateBackendRemote is the HCP Terraform / Terraform Enterprise backend
// kind. The collector's owner-side scopes use it for both the "remote" backend
// and the "cloud" block, so the consumer side folds "cloud" into it too.
const remoteStateBackendRemote = "remote"

// remoteStateDefaultTFEHostname is the host HCP Terraform implies when a
// remote backend config omits hostname, matching the collector's default.
const remoteStateDefaultTFEHostname = "app.terraform.io"

func normalizeRemoteStateBackendKind(raw string) string {
	kind := strings.ToLower(strings.TrimSpace(raw))
	if kind == "cloud" {
		return remoteStateBackendRemote
	}
	return kind
}

// remoteStateTFELocator builds "tfe://<hostname>/<organization>/<workspace>",
// the collector's owner-side locator for one HCP Terraform or Terraform
// Enterprise workspace. The workspace comes from the parser's flat
// "workspace" / "workspaces.name" keys or a state config's nested
// workspaces.name. A workspaces.prefix names several states, so it, a missing
// organization, or a segment containing "/" yields no locator.
func remoteStateTFELocator(cfg map[string]any) string {
	hostname := strings.ToLower(strings.TrimSpace(CoerceJSONString(cfg["hostname"])))
	if hostname == "" {
		hostname = remoteStateDefaultTFEHostname
	}
	organization := strings.TrimSpace(CoerceJSONString(cfg["organization"]))
	workspace := strings.TrimSpace(CoerceJSONString(cfg["workspace"]))
	if workspace == "" {
		workspace = strings.TrimSpace(CoerceJSONString(cfg["workspaces.name"]))
	}
	if workspaces, ok := cfg["workspaces"].(map[string]any); ok && workspace == "" {
		workspace = strings.TrimSpace(CoerceJSONString(workspaces["name"]))
	}
	if organization == "" || workspace == "" || strings.Contains(hostname, "/") ||
		strings.Contains(organization, "/") || strings.Contains(workspace, "/") {
		return ""
	}
	return "tfe://" + hostname + "/" + organization + "/" + workspace
}

// remoteStateBucketLocator reads the S3 bucket, and whether it is a literal,
// from a terraform_data_sources row's remote_state_locator map, independent
// of the key's literalness. The for_each key-template path needs the bucket
// even though its key only becomes literal per instance.
func remoteStateBucketLocator(entry map[string]any) (bucket string, bucketExact bool) {
	locator, _ := entry["remote_state_locator"].(map[string]any)
	if literal, _ := locator["bucket_is_literal"].(bool); literal {
		bucket = strings.TrimSpace(CoerceJSONString(locator["bucket"]))
	}
	return bucket, bucket != ""
}

// remoteStateKeyLocator reads the S3 state key, and the bucket when literal,
// from a terraform_data_sources row's remote_state_locator map (issue
// #12701). It returns an empty key unless the key is a literal: the unique-key
// fallback never resolves an interpolated key. Only S3 is supported, matching
// coretfstate.EvaluateBackendStateKeys on the owner side.
func remoteStateKeyLocator(backendKind string, entry map[string]any) (stateKey, bucket string, bucketExact bool) {
	if backendKind != string(coretfstate.BackendS3) {
		return "", "", false
	}
	locator, _ := entry["remote_state_locator"].(map[string]any)
	if literal, _ := locator["key_is_literal"].(bool); !literal {
		return "", "", false
	}
	stateKey = strings.TrimSpace(CoerceJSONString(locator["key"]))
	if stateKey == "" || strings.HasSuffix(stateKey, "/") {
		return "", "", false
	}
	if literal, _ := locator["bucket_is_literal"].(bool); literal {
		bucket = strings.TrimSpace(CoerceJSONString(locator["bucket"]))
	}
	return stateKey, bucket, bucket != ""
}

// remoteStateDataName extracts the data source name from a
// data.terraform_remote_state state address, ignoring module prefixes and
// instance indexes. It returns "" for any other address shape.
func remoteStateDataName(addr string) string {
	normalized, ok := normalizeHCLRemoteStateAddress(addr)
	if !ok {
		return ""
	}
	const marker = "data.terraform_remote_state."
	i := strings.LastIndex(normalized, marker)
	if i < 0 {
		return ""
	}
	rest := normalized[i+len(marker):]
	if dot := strings.Index(rest, "."); dot >= 0 {
		rest = rest[:dot]
	}
	return strings.TrimSpace(rest)
}

// remoteStateKeyTemplate returns the S3 state key template from a
// terraform_data_sources row's remote_state_locator when the key is not a
// literal but every interpolation in it is exactly ${each.key} or
// ${count.index} — the two placeholders a state address instance key can
// safely supply. Any other interpolation yields "" (fail closed).
func remoteStateKeyTemplate(backendKind string, entry map[string]any) string {
	if backendKind != "s3" {
		return ""
	}
	locator, _ := entry["remote_state_locator"].(map[string]any)
	if literal, _ := locator["key_is_literal"].(bool); literal {
		return ""
	}
	key := strings.TrimSpace(CoerceJSONString(locator["key"]))
	if key == "" || strings.HasSuffix(key, "/") || strings.Contains(key, "{{") {
		return ""
	}
	rest := key
	found := false
	for {
		i := strings.Index(rest, "${")
		if i < 0 {
			break
		}
		switch {
		case strings.HasPrefix(rest[i:], "${each.key}"):
			rest = rest[i+len("${each.key}"):]
		case strings.HasPrefix(rest[i:], "${count.index}"):
			rest = rest[i+len("${count.index}"):]
		default:
			return ""
		}
		found = true
	}
	if !found {
		return ""
	}
	return key
}
