// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ssmhost

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/filters"
)

// Filter scopes last-complete-capture SSM host fact envelope loads. At least one
// selector (InstanceIDs, Hosts, or ScopeIDs) is required unless AllowAll is
// true, preventing accidental unbounded scans.
type Filter struct {
	FactKinds   []string
	InstanceIDs []string
	Hosts       []cloud.SSMHostTuple
	ScopeIDs    []string
	AllowAll    bool
	Limit       int
}

// PackageFilter scopes last-capture aws_ssm_host_application loads by
// package identifier, application name, or lowercase name prefixes, optionally
// scoped by hosts or scopes.
type PackageFilter struct {
	PackageIDs           []string
	Names                []string
	NamePrefixes         []string
	CaseInsensitiveNames bool
	ScopeIDs             []string
	Hosts                []cloud.SSMHostTuple
	Limit                int
}

// BuildActiveHostFactsSQL constructs the parameterized SQL query and args for
// one page of last-complete-capture SSM host fact envelopes. First-page and
// cursor-page statements remain structurally distinct (no optional cursor OR predicate).
func BuildActiveHostFactsSQL(filter Filter, cursor string, pageLimit int) (string, []any, error) {
	if pageLimit <= 0 {
		return "", nil, fmt.Errorf("ssmhost: invalid pageLimit %d", pageLimit)
	}
	normalized, err := normalizeFilter(filter)
	if err != nil {
		return "", nil, err
	}
	if !normalized.AllowAll &&
		len(normalized.InstanceIDs) == 0 &&
		len(normalized.Hosts) == 0 &&
		len(normalized.ScopeIDs) == 0 {
		return "", nil, fmt.Errorf("ssmhost: Filter requires at least one selector or AllowAll")
	}

	b, err := newSQLBuilder(normalized.FactKinds)
	if err != nil {
		return "", nil, err
	}
	b.addScopeFilter(normalized.ScopeIDs)
	b.addInstanceFilter(normalized.InstanceIDs)
	b.addHostFilter(normalized.Hosts)
	return b.finish(cursor, pageLimit), b.args, nil
}

// BuildActiveApplicationFactsSQL constructs the parameterized SQL query and
// args for one page of last-capture aws_ssm_host_application envelopes.
func BuildActiveApplicationFactsSQL(filter PackageFilter, cursor string, pageLimit int) (string, []any, error) {
	if pageLimit <= 0 {
		return "", nil, fmt.Errorf("ssmhost: invalid pageLimit %d", pageLimit)
	}
	normalized := normalizePackageFilter(filter)
	if len(normalized.PackageIDs) == 0 && len(normalized.Names) == 0 && len(normalized.NamePrefixes) == 0 {
		return "", nil, fmt.Errorf("ssmhost: PackageFilter requires at least one package_id, name, or name_prefix")
	}

	b, err := newSQLBuilder([]string{cloud.SSMHostApplicationFactKind})
	if err != nil {
		return "", nil, err
	}
	b.addPackagePredicate(normalized)
	b.addScopeFilter(normalized.ScopeIDs)
	b.addHostFilter(normalized.Hosts)
	return b.finish(cursor, pageLimit), b.args, nil
}

type sqlBuilder struct {
	clauses []string
	args    []any
}

func newSQLBuilder(factKinds []string) (*sqlBuilder, error) {
	clause, err := literalFactKindPredicate(factKinds)
	if err != nil {
		return nil, err
	}
	return &sqlBuilder{
		clauses: []string{clause},
	}, nil
}

func literalFactKindPredicate(factKinds []string) (string, error) {
	switch len(factKinds) {
	case 1:
		switch factKinds[0] {
		case cloud.SSMHostApplicationFactKind:
			return "fact.fact_kind = '" + cloud.SSMHostApplicationFactKind + "'", nil
		case cloud.SSMHostPlatformFactKind:
			return "fact.fact_kind = '" + cloud.SSMHostPlatformFactKind + "'", nil
		}
	case 2:
		if factKinds[0] == cloud.SSMHostApplicationFactKind && factKinds[1] == cloud.SSMHostPlatformFactKind {
			return "fact.fact_kind IN ('" + cloud.SSMHostApplicationFactKind + "', '" + cloud.SSMHostPlatformFactKind + "')", nil
		}
	}
	return "", fmt.Errorf("ssmhost: unsupported fact kinds %v", factKinds)
}

func (b *sqlBuilder) bind(arg any) string {
	b.args = append(b.args, arg)
	return "$" + strconv.Itoa(len(b.args))
}

func (b *sqlBuilder) addScopeFilter(scopeIDs []string) {
	if len(scopeIDs) == 0 {
		return
	}
	p := b.bind(array.StringArray(scopeIDs))
	b.clauses = append(b.clauses, "fact.scope_id = ANY("+p+")")
}

func (b *sqlBuilder) addInstanceFilter(instanceIDs []string) {
	if len(instanceIDs) == 0 {
		return
	}
	p := b.bind(array.StringArray(instanceIDs))
	b.clauses = append(b.clauses, "fact.payload->>'instance_id' = ANY("+p+")")
}

func (b *sqlBuilder) addHostFilter(hosts []cloud.SSMHostTuple) {
	if len(hosts) == 0 {
		return
	}
	partitions := make([]string, len(hosts))
	accounts := make([]string, len(hosts))
	regions := make([]string, len(hosts))
	instances := make([]string, len(hosts))
	for i, host := range hosts {
		partitions[i] = host.Partition
		accounts[i] = host.AccountID
		regions[i] = host.Region
		instances[i] = host.InstanceID
	}
	instanceFilter := cleanNonEmpty(instances, false)
	if len(instanceFilter) > 0 {
		pInstFilter := b.bind(array.StringArray(instanceFilter))
		b.clauses = append(b.clauses, "fact.payload->>'instance_id' = ANY("+pInstFilter+")")
	}
	pPart := b.bind(array.StringArray(partitions))
	pAcct := b.bind(array.StringArray(accounts))
	pReg := b.bind(array.StringArray(regions))
	pInst := b.bind(array.StringArray(instances))
	b.clauses = append(b.clauses, fmt.Sprintf(`EXISTS (
	SELECT 1
	FROM UNNEST(%s::text[], %s::text[], %s::text[], %s::text[]) AS target(partition, account_id, region, instance_id)
	WHERE (target.partition = '' OR COALESCE(fact.payload->>'partition', '') = target.partition)
		AND (target.account_id = '' OR COALESCE(fact.payload->>'account_id', '') = target.account_id)
		AND (target.region = '' OR COALESCE(fact.payload->>'region', '') = target.region)
		AND COALESCE(fact.payload->>'instance_id', '') = target.instance_id
)`, pPart, pAcct, pReg, pInst))
}

func (b *sqlBuilder) addPackagePredicate(filter PackageFilter) {
	nameExpr := "fact.payload->>'name'"
	if filter.CaseInsensitiveNames {
		nameExpr = "LOWER(COALESCE(fact.payload->>'name', ''))"
	}
	var arms []string
	if len(filter.PackageIDs) > 0 {
		pPkg := b.bind(array.StringArray(filter.PackageIDs))
		arms = append(arms, fmt.Sprintf("fact.payload->>'package_id' = ANY(%s)", pPkg))
	}
	if len(filter.Names) > 0 {
		pName := b.bind(array.StringArray(filter.Names))
		arms = append(arms, fmt.Sprintf("%s = ANY(%s)", nameExpr, pName))
	}
	for _, prefix := range filter.NamePrefixes {
		pPref := b.bind(escapeSQLLikePrefix(prefix) + "%")
		arms = append(arms, fmt.Sprintf("LOWER(COALESCE(fact.payload->>'name', '')) LIKE %s ESCAPE '\\'", pPref))
	}
	if len(arms) == 1 {
		b.clauses = append(b.clauses, arms[0])
	} else if len(arms) > 1 {
		b.clauses = append(b.clauses, "("+strings.Join(arms, " OR ")+")")
	}
}

func escapeSQLLikePrefix(prefix string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(prefix)
}

// finish wraps the candidate predicates in the last-complete-capture
// resolution and appends keyset order and limit.
func (b *sqlBuilder) finish(cursor string, pageLimit int) string {
	var sb strings.Builder
	sb.WriteString(LastCaptureSQLHead)
	sb.WriteString("\nSELECT")
	sb.WriteString(CandidateColumns)
	sb.WriteString("\nFROM fact_records fact\nWHERE fact.domain_family = 'cloud_infra'\n\tAND fact.is_tombstone = FALSE")
	for _, clause := range b.clauses {
		sb.WriteString("\n\tAND ")
		sb.WriteString(clause)
	}
	if cursor != "" {
		pCursor := b.bind(cursor)
		sb.WriteString("\n\tAND fact.fact_id > ")
		sb.WriteString(pCursor)
	}
	sb.WriteString(LastCaptureSQLTail)
	sb.WriteString("\nORDER BY candidate.fact_id ASC\nLIMIT ")
	sb.WriteString(b.bind(pageLimit))
	return sb.String()
}

func normalizeFilter(filter Filter) (Filter, error) {
	kinds, err := validateSSMHostFactKinds(filter.FactKinds)
	if err != nil {
		return Filter{}, err
	}
	return Filter{
		FactKinds:   kinds,
		InstanceIDs: cleanNonEmpty(filter.InstanceIDs, false),
		Hosts:       normalizeHosts(filter.Hosts),
		ScopeIDs:    cleanNonEmpty(filter.ScopeIDs, false),
		AllowAll:    filter.AllowAll,
		Limit:       filter.Limit,
	}, nil
}

func normalizePackageFilter(filter PackageFilter) PackageFilter {
	return PackageFilter{
		PackageIDs:           cleanNonEmpty(filter.PackageIDs, false),
		Names:                cleanNonEmpty(filter.Names, filter.CaseInsensitiveNames),
		NamePrefixes:         cleanNonEmpty(filter.NamePrefixes, true),
		CaseInsensitiveNames: filter.CaseInsensitiveNames,
		ScopeIDs:             cleanNonEmpty(filter.ScopeIDs, false),
		Hosts:                normalizeHosts(filter.Hosts),
		Limit:                filter.Limit,
	}
}

func validateSSMHostFactKinds(raw []string) ([]string, error) {
	cleaned := filters.CleanFactKinds(raw)
	if len(cleaned) == 0 {
		return []string{cloud.SSMHostApplicationFactKind, cloud.SSMHostPlatformFactKind}, nil
	}
	hasApp, hasPlatform := false, false
	for _, kind := range cleaned {
		switch kind {
		case cloud.SSMHostApplicationFactKind:
			hasApp = true
		case cloud.SSMHostPlatformFactKind:
			hasPlatform = true
		default:
			return nil, fmt.Errorf("ssmhost: unsupported fact kind %q", kind)
		}
	}
	var out []string
	if hasApp {
		out = append(out, cloud.SSMHostApplicationFactKind)
	}
	if hasPlatform {
		out = append(out, cloud.SSMHostPlatformFactKind)
	}
	return out, nil
}

func cleanNonEmpty(values []string, lower bool) []string {
	if len(values) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		trimmed := strings.TrimSpace(value)
		if lower {
			trimmed = strings.ToLower(trimmed)
		}
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	sort.Strings(out)
	return out
}

func normalizeHosts(hosts []cloud.SSMHostTuple) []cloud.SSMHostTuple {
	if len(hosts) == 0 {
		return nil
	}
	seen := make(map[cloud.SSMHostTuple]struct{}, len(hosts))
	out := make([]cloud.SSMHostTuple, 0, len(hosts))
	for _, host := range hosts {
		cleaned := cloud.SSMHostTuple{
			Partition:  strings.TrimSpace(host.Partition),
			AccountID:  strings.TrimSpace(host.AccountID),
			Region:     strings.TrimSpace(host.Region),
			InstanceID: strings.TrimSpace(host.InstanceID),
		}
		if cleaned.InstanceID == "" {
			continue
		}
		if _, ok := seen[cleaned]; ok {
			continue
		}
		seen[cleaned] = struct{}{}
		out = append(out, cleaned)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Partition != out[j].Partition {
			return out[i].Partition < out[j].Partition
		}
		if out[i].AccountID != out[j].AccountID {
			return out[i].AccountID < out[j].AccountID
		}
		if out[i].Region != out[j].Region {
			return out[i].Region < out[j].Region
		}
		return out[i].InstanceID < out[j].InstanceID
	})
	return out
}
