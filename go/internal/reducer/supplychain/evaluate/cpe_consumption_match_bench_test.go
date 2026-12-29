// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate

import (
	"fmt"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
)

// benchmarkCPEConsumptionIndex builds one pass-shaped evidence set: mostly
// non-matching Maven rows (the per-product full scan the bridge does today),
// a handful of exact and mapped hits, and SSM host observations. The product
// list mixes exact, mapped, and no-match advisories.
func benchmarkCPEConsumptionIndex() SupplyChainImpactIndex {
	index := SupplyChainImpactIndex{
		Consumption: map[string][]supplychainmodel.PackageConsumption{},
	}
	for i := 0; i < 1000; i++ {
		row := supplychainmodel.PackageConsumption{
			FactID:          fmt.Sprintf("consume-bench-%d", i),
			PackageID:       fmt.Sprintf("pkg:maven/org.example/lib-%d@1.0.%d", i%50, i%7),
			RepositoryID:    fmt.Sprintf("repo-bench-%d", i%10),
			ObservedVersion: fmt.Sprintf("1.0.%d", i%7),
			EvidenceKind:    "reducer_package_consumption_correlation",
		}
		index.Consumption[row.PackageID] = append(index.Consumption[row.PackageID], row)
	}
	index.Consumption["pkg:maven/org.apache.tomcat/tomcat@9.0.80"] = []supplychainmodel.PackageConsumption{{
		FactID:          "consume-bench-tomcat",
		PackageID:       "pkg:maven/org.apache.tomcat/tomcat@9.0.80",
		RepositoryID:    "repo-bench-hit",
		ObservedVersion: "9.0.80",
		EvidenceKind:    "reducer_package_consumption_correlation",
	}}
	for i := 0; i < 200; i++ {
		index.hostApps = append(index.hostApps, supplychainmodel.HostApplication{
			FactID:     fmt.Sprintf("ssm-bench-%d", i),
			InstanceID: fmt.Sprintf("i-bench%04d", i),
			Name:       fmt.Sprintf("Bench Service %d", i),
			Version:    "2.3.1",
		})
	}
	index.hostApps = append(index.hostApps, supplychainmodel.HostApplication{
		FactID:     "ssm-bench-tomcat",
		InstanceID: "i-benchhit",
		Name:       "Apache Tomcat",
		Version:    "8.5.99",
	})
	// Mirror the production index builder: the matcher must measure the
	// prebuilt-index path, not the zero-value fallback.
	index.cpeIndex = buildCPEConsumptionRowIndex(index.Consumption, index.hostApps)
	return index
}

func benchmarkCPEProducts() []supplychainmodel.AffectedProduct {
	products := make([]supplychainmodel.AffectedProduct, 0, 100)
	for i := 0; i < 100; i++ {
		criteria := "cpe:2.3:a:example:nomatch:*:*:*:*:*:*:*:*"
		switch i % 10 {
		case 0:
			criteria = "cpe:2.3:a:apache:tomcat:*:*:*:*:*:*:*:*"
		case 1:
			criteria = "cpe:2.3:a:jboss:seam:*:*:*:*:*:*:*:*"
		}
		products = append(products, supplychainmodel.AffectedProduct{
			CVEID:                 fmt.Sprintf("CVE-2026-%05d", i),
			Criteria:              criteria,
			MatchCriteriaID:       fmt.Sprintf("bench-match-%d", i),
			Vulnerable:            true,
			VersionStartIncluding: "9.0.0",
			VersionEndExcluding:   "9.0.81",
		})
	}
	return products
}

var benchmarkCPEConsumptionSink int

// BenchmarkMatchingConsumptionProductImpactPaths measures the CPE bridge
// join over one pass-shaped evidence set: every product scans the whole
// consumption row set and the host observations. The budget this must stay
// inside is the reducer pass duration budget; the figure below is the
// before/after anchor for the pre-indexed join.
func BenchmarkMatchingConsumptionProductImpactPaths(b *testing.B) {
	index := benchmarkCPEConsumptionIndex()
	products := benchmarkCPEProducts()
	b.ResetTimer()
	for n := 0; n < b.N; n++ {
		matched := 0
		for _, product := range products {
			matched += len(matchingConsumptionProductImpactPaths(product, index))
		}
		benchmarkCPEConsumptionSink = matched
	}
	// The sink assignment keeps the join from being optimized away; this
	// asserts it: a fixture that matches nothing would measure an empty
	// loop instead of the join.
	if benchmarkCPEConsumptionSink == 0 {
		b.Fatal("benchmark fixture matched nothing: the measured loop does no join work")
	}
}
