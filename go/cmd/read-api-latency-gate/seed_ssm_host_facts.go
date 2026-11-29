// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/ssmhost"
)

// SSM host inventory corpus (#11808). GET /api/v0/cloud/ssm-host-inventory
// reads aws_ssm_host_application and aws_ssm_host_platform facts from
// fact_records (query.buildSSMHostActiveFactsSQL): it joins each fact to its
// scope's active generation, ranks hosts with DENSE_RANK, and keeps the first
// offset+limit+1 hosts. Before this seed the gate wrote none of these facts, so
// the route read zero rows and its work budget (#11170, #11208) was derived from
// an empty read (about 3 buffers per active scope probed). That budget guarded
// nothing: the measured cost with real rows is a different number, and an empty
// read can never exercise the window functions or the page limit.
//
// Scale, and why. Facts land on every ssmHostScopeStride-th scope of the plan:
// 100 of the default 800, so the active-generation join probes a realistic
// spread of scopes instead of one. The default ssmHostDefaultCount hosts (40 per
// anchor scope) is far above the default page prefix (offset 0, limit 10, plus
// one), so the page limit truncates real ranked data; the seed refuses a count
// that would let it read a short fleet again. Each host carries one platform
// fact and ssmHostApplicationsPerHost application facts (the "few" of a real
// capture; production hosts carry hundreds, but the per-host cap and the page
// prefix bound what the read touches, and the host count is what scales the
// window). That is 20,000 active rows at the default, a seed of about a second.
//
// Every anchor scope that has superseded generations also gets one host's
// prior-capture facts on the first superseded generation. The route must never
// select them: they prove the active-generation join predicate bites on real
// stale rows, the same re-ingestion churn the scope plan models.
const (
	// ssmHostScopeStride picks the anchor scopes: every Nth scope of the plan.
	ssmHostScopeStride = 8
	// ssmHostDefaultCount is the default -ssm-host-count.
	ssmHostDefaultCount = 4000
	// ssmHostApplicationsPerHost is the application fact count per host.
	ssmHostApplicationsPerHost = 4
	// ssmHostPagePrefix mirrors query.ssmHostPageBounds for the default page
	// (offset 0, limit 10): the host-rank cap is offset+limit+1.
	ssmHostPagePrefix = 11
	// ssmHostCaptureLag is how far before the seed time the inventory capture
	// sits, so the corpus reads as a fresh capture, not a stale one.
	ssmHostCaptureLag = time.Hour
	// ssmHostStaleCaptureLag is the age of the superseded-generation capture.
	ssmHostStaleCaptureLag = 26 * time.Hour
)

// ssmHostRegions is the region mix hosts cycle through.
var ssmHostRegions = []string{"us-east-1", "us-west-2", "eu-west-1", "ap-southeast-2"}

// ssmHostFactColumns is the fact_records column list the SSM host corpus
// writes. Unlike the other gate seeds it sets schema_version, collector_kind
// and source_confidence to what an AWS collector would write, instead of the
// schema defaults, because the contract names them.
var ssmHostFactColumns = []string{
	"fact_id", "scope_id", "generation_id", "fact_kind", "stable_fact_key",
	"schema_version", "collector_kind", "source_confidence",
	"source_system", "source_fact_key", "observed_at", "ingested_at", "payload",
}

// ssmHostAnchor is one scope that carries SSM host facts: its active
// generation (where the served facts go) and its superseded generations
// (where the stale control rows go).
type ssmHostAnchor struct {
	ScopeID            string
	ActiveGenerationID string
	SupersededIDs      []string
}

// SeedSSMHostFact is one planned SSM host fact_records row.
type SeedSSMHostFact struct {
	FactID       string
	ScopeID      string
	GenerationID string
	Kind         string
	StableKey    string
	Payload      map[string]any
}

// ssmHostAnchorsFromPlan picks every ssmHostScopeStride-th scope of the plan,
// in plan order, with its active and superseded generations.
func ssmHostAnchorsFromPlan(plan SeedPlan) []ssmHostAnchor {
	var anchors []ssmHostAnchor
	for i, s := range plan.Scopes {
		if i%ssmHostScopeStride != 0 {
			continue
		}
		anchor := ssmHostAnchor{ScopeID: s.ScopeID, ActiveGenerationID: s.ActiveGenerationID}
		for _, g := range plan.GenerationsByScope[s.ScopeID] {
			if !g.Active {
				anchor.SupersededIDs = append(anchor.SupersededIDs, g.GenerationID)
			}
		}
		anchors = append(anchors, anchor)
	}
	return anchors
}

// BuildSSMHostFacts deterministically builds hosts hosts, round-robined over
// anchors, each with one platform fact and ssmHostApplicationsPerHost
// application facts on the anchor's active generation, plus one prior-capture
// host's facts on the first superseded generation of every anchor that has
// one. captureTime is the served inventory capture; the same inputs always
// produce the same facts. Empty anchors or a non-positive count yield none.
func BuildSSMHostFacts(anchors []ssmHostAnchor, hosts int, captureTime time.Time) []SeedSSMHostFact {
	if len(anchors) == 0 || hosts <= 0 {
		return nil
	}
	out := make([]SeedSSMHostFact, 0, hosts*(1+ssmHostApplicationsPerHost)+len(anchors)*(1+ssmHostApplicationsPerHost))
	for h := 0; h < hosts; h++ {
		a := anchors[h%len(anchors)]
		out = appendSSMHostFacts(out, a, a.ActiveGenerationID, "a", h, h%len(anchors), captureTime.Add(-ssmHostCaptureLag))
	}
	for ai, a := range anchors {
		if len(a.SupersededIDs) == 0 {
			continue
		}
		// The anchor's first host (h == ai) re-observed in an older capture.
		out = appendSSMHostFacts(out, a, a.SupersededIDs[0], "s", ai, ai, captureTime.Add(-ssmHostStaleCaptureLag))
	}
	return out
}

// appendSSMHostFacts appends one host's platform and application facts. The
// payload spelling is the one the reducer's strict decoders read
// (ssmhost.DecodeApplication, DecodePlatform), and the stable keys are the
// reducer's own (ssmhost.ApplicationStableKey, PlatformStableKey), so the
// corpus cannot drift from the contract it stands in for.
func appendSSMHostFacts(out []SeedSSMHostFact, a ssmHostAnchor, generationID, tag string, host, anchorIndex int, capture time.Time) []SeedSSMHostFact {
	captureText := capture.UTC().Format(time.RFC3339)
	observationText := capture.Add(90 * time.Second).UTC().Format(time.RFC3339)
	account := fmt.Sprintf("%012d", 100000000000+anchorIndex)
	region := ssmHostRegions[(host/len(ssmHostRegions))%len(ssmHostRegions)]
	instance := fmt.Sprintf("i-%017x", host+1)

	platform := ssmhost.Platform{
		Partition: "aws", AccountID: account, Region: region, InstanceID: instance,
		ResourceType: "AWS::EC2::Instance", SourceType: "ssm_inventory",
		PlatformType: ssmStr("Linux"), PlatformName: ssmStr("ExampleLinux"), PlatformVersion: ssmStr("1.0"),
		CaptureTime: ssmStr(captureText), ObservationTime: observationText,
	}
	out = append(out, SeedSSMHostFact{
		FactID:  fmt.Sprintf("ssm-seed-%s-plat-%07d", tag, host),
		ScopeID: a.ScopeID, GenerationID: generationID,
		Kind:      cloud.SSMHostPlatformFactKind,
		StableKey: ssmhost.PlatformStableKey(platform),
		Payload: map[string]any{
			"partition": platform.Partition, "account_id": platform.AccountID,
			"region": platform.Region, "instance_id": platform.InstanceID,
			"resource_type": platform.ResourceType, "source_type": platform.SourceType,
			"platform_type": "Linux", "platform_name": "ExampleLinux", "platform_version": "1.0",
			"capture_time": captureText, "observation_time": observationText,
			"collector_instance_id": "gate-ssm-collector",
		},
	})
	for n := 0; n < ssmHostApplicationsPerHost; n++ {
		name := fmt.Sprintf("example-agent-%d", n)
		version := fmt.Sprintf("1.%d.0", n)
		app := ssmhost.Application{
			Partition: "aws", AccountID: account, Region: region, InstanceID: instance,
			ResourceType: "AWS::EC2::Instance", SourceType: "AWS:Application",
			SchemaVersion: cloud.SSMHostSchemaVersionV1, CaptureTime: captureText,
			Name: ssmStr(name), Version: ssmStr(version), Release: ssmStr("1.example"),
			Epoch: ssmStr("0"), PackageID: ssmStr(name + "-" + version + "-1.example.x86_64"),
			Architecture: ssmStr("x86_64"),
		}
		out = append(out, SeedSSMHostFact{
			FactID:  fmt.Sprintf("ssm-seed-%s-app-%07d-%d", tag, host, n),
			ScopeID: a.ScopeID, GenerationID: generationID,
			Kind:      cloud.SSMHostApplicationFactKind,
			StableKey: ssmhost.ApplicationStableKey(app),
			Payload: map[string]any{
				"partition": app.Partition, "account_id": app.AccountID,
				"region": app.Region, "instance_id": app.InstanceID,
				"resource_type": app.ResourceType, "source_type": app.SourceType,
				"schema_version": app.SchemaVersion, "capture_time": app.CaptureTime,
				"name": name, "version": version, "release": "1.example", "epoch": "0",
				"package_id":   *app.PackageID,
				"architecture": "x86_64", "collector_instance_id": "gate-ssm-collector",
			},
		})
	}
	return out
}

// ssmStr returns a pointer to s, for the reducer's optional string fields.
func ssmStr(s string) *string { return &s }

// ssmHostEnvelope wraps one planned fact in the envelope the reducer's
// decoders take.
func ssmHostEnvelope(f SeedSSMHostFact) facts.Envelope {
	return facts.Envelope{FactID: f.FactID, FactKind: f.Kind, Payload: f.Payload}
}

// SelectedSSMHostRows applies the handler's active-fact predicates (the
// fact-kind filter, and the join to the scope's active generation with
// scope_generations.status = 'active') to the planned facts, and returns the
// rows the route would read and the distinct hosts among them.
func SelectedSSMHostRows(plan SeedPlan, planned []SeedSSMHostFact) (rows, hosts int) {
	activeGeneration := make(map[string]string, len(plan.Scopes))
	for _, s := range plan.Scopes {
		activeGeneration[s.ScopeID] = s.ActiveGenerationID
	}
	statusActive := map[string]bool{}
	for _, gens := range plan.GenerationsByScope {
		for _, g := range gens {
			statusActive[g.GenerationID] = g.Active
		}
	}
	seen := map[[4]string]bool{}
	for _, f := range planned {
		if f.Kind != cloud.SSMHostApplicationFactKind && f.Kind != cloud.SSMHostPlatformFactKind {
			continue
		}
		if activeGeneration[f.ScopeID] != f.GenerationID || !statusActive[f.GenerationID] {
			continue
		}
		rows++
		seen[[4]string{
			fmt.Sprint(f.Payload["partition"]), fmt.Sprint(f.Payload["account_id"]),
			fmt.Sprint(f.Payload["region"]), fmt.Sprint(f.Payload["instance_id"]),
		}] = true
	}
	return rows, len(seen)
}

// checkSSMHostCorpus fails when the planned corpus would let the route read a
// short or empty fleet again: the handler's predicates must select rows, and
// the selected hosts must outnumber the default page prefix so the host-rank
// cap truncates. It is the guard that keeps #11808 from recurring.
func checkSSMHostCorpus(plan SeedPlan, planned []SeedSSMHostFact) error {
	rows, hosts := SelectedSSMHostRows(plan, planned)
	if rows == 0 {
		return fmt.Errorf("ssm host corpus selects no rows through the active-generation predicates: the route would read an empty fleet (#11808)")
	}
	if hosts <= ssmHostPagePrefix {
		return fmt.Errorf("ssm host corpus selects %d hosts, need more than the page prefix %d so the page limit truncates (-ssm-host-count too small)", hosts, ssmHostPagePrefix)
	}
	return nil
}

// ssmHostRows shapes planned facts into rows matching ssmHostFactColumns.
func ssmHostRows(planned []SeedSSMHostFact, now time.Time) ([][]any, error) {
	rows := make([][]any, 0, len(planned))
	for _, f := range planned {
		payload, err := json.Marshal(f.Payload)
		if err != nil {
			return nil, fmt.Errorf("marshal payload for ssm host fact %s: %w", f.FactID, err)
		}
		rows = append(rows, []any{
			f.FactID, f.ScopeID, f.GenerationID, f.Kind, f.StableKey,
			cloud.SSMHostSchemaVersionV1, "aws", facts.SourceConfidenceReported,
			"aws", f.FactID, now, now, payload,
		})
	}
	return rows, nil
}

// seedSSMHostCorpus plans, checks, and bulk-inserts the SSM host corpus, and
// returns the number of fact_records rows written (for the exact-count
// read-back). It refuses a corpus the handler's predicates would not select.
func seedSSMHostCorpus(ctx context.Context, pool *pgxpool.Pool, plan SeedPlan, hosts int, now time.Time) (int, error) {
	anchors := ssmHostAnchorsFromPlan(plan)
	planned := BuildSSMHostFacts(anchors, hosts, now)
	if err := checkSSMHostCorpus(plan, planned); err != nil {
		return 0, err
	}
	fmt.Fprintf(os.Stderr, "read-api-latency-gate: seeding %d ssm host facts for %d hosts across %d scopes (the corpus /cloud/ssm-host-inventory reads)\n",
		len(planned), hosts, len(anchors))
	rows, err := ssmHostRows(planned, now)
	if err != nil {
		return 0, err
	}
	if _, err := pool.CopyFrom(ctx,
		pgx.Identifier{"fact_records"}, ssmHostFactColumns, pgx.CopyFromRows(rows),
	); err != nil {
		return 0, fmt.Errorf("seed ssm host fact_records: %w", err)
	}
	return len(planned), nil
}
