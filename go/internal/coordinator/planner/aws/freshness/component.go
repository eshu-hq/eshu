// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package freshness

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	awsfreshness "github.com/eshu-hq/eshu/go/internal/coordinator/aws/freshness"
)

// ErrInvalidComponentTargetScopes reports an AWS component activation whose
// config block has no target_scopes list in the strict host shape. The root
// router treats such an activation as unroutable rather than guessing which
// account, regions, or services it collects (#12470).
var ErrInvalidComponentTargetScopes = errors.New("invalid AWS component activation target_scopes")

// ComponentTargetScope is one target_scopes entry of an AWS component
// activation's config block. Regions and services are trimmed and lowercased,
// matching how the collector-aws-cloud component reads them. AllowedServices
// keeps every name, including ones the in-tree vocabulary does not know (for
// example trustedadvisor): such a name never matches a freshness trigger, but
// it does not make the activation unroutable.
type ComponentTargetScope struct {
	AccountID       string
	AllowedRegions  []string
	AllowedServices []string
}

type componentTargetScopeEntry struct {
	AccountID       *string   `json:"account_id"`
	AllowedRegions  *[]string `json:"allowed_regions"`
	AllowedServices *[]string `json:"allowed_services"`
}

// ParseComponentTargetScopes decodes target_scopes from an AWS component
// activation's config block (activation.Config.ComponentConfig). The block
// must be a JSON object whose target_scopes is a non-empty list of objects,
// each with a 12 digit account_id string and non-empty allowed_regions and
// allowed_services string lists with no blank or "*" entries. Other keys in
// the block or in an entry (assume_role, credentials, per-service settings)
// are ignored. Any other shape returns an error wrapping
// ErrInvalidComponentTargetScopes.
func ParseComponentTargetScopes(componentConfig json.RawMessage) ([]ComponentTargetScope, error) {
	trimmed := bytes.TrimSpace(componentConfig)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, fmt.Errorf("%w: config block is empty", ErrInvalidComponentTargetScopes)
	}
	var block struct {
		TargetScopes json.RawMessage `json:"target_scopes"`
	}
	if err := json.Unmarshal(trimmed, &block); err != nil {
		return nil, fmt.Errorf("%w: config block: %w", ErrInvalidComponentTargetScopes, err)
	}
	var entries []json.RawMessage
	if err := json.Unmarshal(block.TargetScopes, &entries); err != nil || len(entries) == 0 {
		return nil, fmt.Errorf("%w: target_scopes must be a non-empty list", ErrInvalidComponentTargetScopes)
	}
	scopes := make([]ComponentTargetScope, 0, len(entries))
	for index, raw := range entries {
		scope, err := parseComponentTargetScopeEntry(raw)
		if err != nil {
			return nil, fmt.Errorf("%w: target_scopes[%d]: %w", ErrInvalidComponentTargetScopes, index, err)
		}
		scopes = append(scopes, scope)
	}
	return scopes, nil
}

func parseComponentTargetScopeEntry(raw json.RawMessage) (ComponentTargetScope, error) {
	if trimmed := bytes.TrimSpace(raw); len(trimmed) == 0 || trimmed[0] != '{' {
		return ComponentTargetScope{}, fmt.Errorf("entry must be an object")
	}
	var entry componentTargetScopeEntry
	if err := json.Unmarshal(raw, &entry); err != nil {
		return ComponentTargetScope{}, err
	}
	if entry.AccountID == nil || !isAccountID(strings.TrimSpace(*entry.AccountID)) {
		return ComponentTargetScope{}, fmt.Errorf("account_id must be a 12 digit AWS account ID string")
	}
	regions, err := componentStringList(entry.AllowedRegions, "allowed_regions")
	if err != nil {
		return ComponentTargetScope{}, err
	}
	services, err := componentStringList(entry.AllowedServices, "allowed_services")
	if err != nil {
		return ComponentTargetScope{}, err
	}
	return ComponentTargetScope{
		AccountID:       strings.TrimSpace(*entry.AccountID),
		AllowedRegions:  regions,
		AllowedServices: services,
	}, nil
}

func componentStringList(values *[]string, field string) ([]string, error) {
	if values == nil || len(*values) == 0 {
		return nil, fmt.Errorf("%s must be a non-empty list", field)
	}
	cleaned := make([]string, 0, len(*values))
	for _, value := range *values {
		value = strings.ToLower(strings.TrimSpace(value))
		switch value {
		case "":
			return nil, fmt.Errorf("%s must not contain empty entries", field)
		case "*":
			return nil, fmt.Errorf("%s must not contain wildcard entries", field)
		}
		cleaned = append(cleaned, value)
	}
	return cleaned, nil
}

// MatchComponentTarget reports whether any scope authorizes target and, if so,
// the number of allowed_services in the narrowest matching entry, which the
// root router uses as its first tie-break. An entry matches when its account
// equals the target account, its allowed_services contains the target
// service, and its allowed_regions contains the target region or the target
// region is awsfreshness.GlobalRegion (a global family has no concrete region
// to list). Target values are trimmed and lowercased before comparison.
func MatchComponentTarget(target awsfreshness.Target, scopes []ComponentTargetScope) (int, bool) {
	account := strings.TrimSpace(target.AccountID)
	region := strings.ToLower(strings.TrimSpace(target.Region))
	service := strings.ToLower(strings.TrimSpace(target.ServiceKind))
	width, matched := 0, false
	for _, scope := range scopes {
		if scope.AccountID != account || !slices.Contains(scope.AllowedServices, service) {
			continue
		}
		if region != awsfreshness.GlobalRegion && !slices.Contains(scope.AllowedRegions, region) {
			continue
		}
		if !matched || len(scope.AllowedServices) < width {
			width, matched = len(scope.AllowedServices), true
		}
	}
	return width, matched
}
