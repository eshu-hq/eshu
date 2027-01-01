// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package domain

import (
	"fmt"
	"regexp"
	"sort"
	"sync"
)

// Canonical stateless reducer worker lane names (#11939). The reducer root
// aliases these so a rule-pack manifest can name a lane without importing the
// reducer root.
const (
	// WorkerLaneVulnImpact is the vulnerability-impact and advisory-group lane.
	WorkerLaneVulnImpact = "reducer-vuln-impact"
	// WorkerLaneCodeSearch is the code graph, documentation, and search lane.
	WorkerLaneCodeSearch = "reducer-code-search"
	// WorkerLaneCloudInfra is the cloud resource, IAM, posture, and runtime lane.
	WorkerLaneCloudInfra = "reducer-cloud-infra"
	// WorkerLaneCorrelation is the workload, deployment, and CI/CD lane.
	WorkerLaneCorrelation = "reducer-correlation"
)

// rulePackDomainRE bounds a manifest-declared domain identifier so it is a safe
// fact_work_items domain and metric label value.
var rulePackDomainRE = regexp.MustCompile(`^[a-z][a-z0-9_]{2,63}$`)

var (
	rulePackMu      sync.RWMutex
	rulePackDomains = map[Domain]string{}
)

// IsCanonicalWorkerLane reports whether name is one of the four canonical
// reducer worker lanes.
func IsCanonicalWorkerLane(name string) bool {
	switch name {
	case WorkerLaneVulnImpact, WorkerLaneCodeSearch, WorkerLaneCloudInfra, WorkerLaneCorrelation:
		return true
	default:
		return false
	}
}

// RegisterRulePackDomain adds one domain declared by a validated rule-pack
// manifest to the reducer domain catalog and assigns it to a canonical worker
// lane. It fails closed: the identifier must match [a-z][a-z0-9_]{2,63}, the
// lane must be canonical, and the domain must not already belong to the static
// catalog, the projection domains, or another lane. Re-registering the same
// domain on the same lane is a no-op, so an idempotent startup is safe.
//
// The returned func removes the registration. Production never calls it; it
// lets a test restore the process-wide catalog.
func RegisterRulePackDomain(domain Domain, lane string) (func(), error) {
	if !rulePackDomainRE.MatchString(string(domain)) {
		return nil, fmt.Errorf("rule-pack domain %q must match %s", domain, rulePackDomainRE)
	}
	if !IsCanonicalWorkerLane(lane) {
		return nil, fmt.Errorf("rule-pack domain %q names unknown worker lane %q", domain, lane)
	}
	if _, static := knownDomains[domain]; static {
		return nil, fmt.Errorf("rule-pack domain %q collides with a built-in reducer domain", domain)
	}
	if domain == DomainSearchVectorBuild {
		return nil, fmt.Errorf("rule-pack domain %q collides with a reserved domain", domain)
	}
	for _, projection := range ProjectionDomains() {
		if projection == domain {
			return nil, fmt.Errorf("rule-pack domain %q collides with a projection domain", domain)
		}
	}
	rulePackMu.Lock()
	defer rulePackMu.Unlock()
	if existing, ok := rulePackDomains[domain]; ok {
		if existing != lane {
			return nil, fmt.Errorf("rule-pack domain %q is already assigned to lane %q", domain, existing)
		}
		return func() {}, nil
	}
	rulePackDomains[domain] = lane
	return func() {
		rulePackMu.Lock()
		delete(rulePackDomains, domain)
		rulePackMu.Unlock()
	}, nil
}

// RegisterEmbeddedRulePackDomain registers a first-party embedded rule-pack
// domain. Unlike RegisterRulePackDomain (which rejects any collision with
// built-in domains so external packs cannot hijack them), an embedded pack may
// bind to an already-declared built-in domain whose worker lane lives in
// reducer.CanonicalWorkerLanes(). Malformed identifiers, unknown lanes,
// reserved domains, and projection domains still fail closed.
func RegisterEmbeddedRulePackDomain(domain Domain, lane string) (func(), error) {
	if !rulePackDomainRE.MatchString(string(domain)) {
		return nil, fmt.Errorf("rule-pack domain %q must match %s", domain, rulePackDomainRE)
	}
	if !IsCanonicalWorkerLane(lane) {
		return nil, fmt.Errorf("rule-pack domain %q names unknown worker lane %q", domain, lane)
	}
	if _, static := knownDomains[domain]; static {
		existing, ok := staticWorkerLane(domain)
		if !ok {
			return nil, fmt.Errorf("built-in reducer domain %q has no static worker lane", domain)
		}
		if existing != lane {
			return nil, fmt.Errorf("embedded rule-pack domain %q declares worker_lane %q, want built-in lane %q", domain, lane, existing)
		}
		return func() {}, nil
	}
	return RegisterRulePackDomain(domain, lane)
}

// RulePackLane returns the worker lane a rule-pack-registered domain is
// assigned to.
func RulePackLane(domain Domain) (string, bool) {
	rulePackMu.RLock()
	lane, ok := rulePackDomains[domain]
	rulePackMu.RUnlock()
	return lane, ok
}

// RulePackDomainsByLane returns the rule-pack-registered domains grouped by
// lane, each list sorted, so the reducer root can merge them into its
// canonical lane catalog.
func RulePackDomainsByLane() map[string][]Domain {
	rulePackMu.RLock()
	out := make(map[string][]Domain)
	for domain, lane := range rulePackDomains {
		out[lane] = append(out[lane], domain)
	}
	rulePackMu.RUnlock()
	for _, domains := range out {
		sort.Slice(domains, func(i, j int) bool { return domains[i] < domains[j] })
	}
	return out
}
