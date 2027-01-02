// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rolechain

import (
	"context"
	"os"
	"sort"
	"testing"
	"time"

	"github.com/eshu-hq/eshu-sdk/reducer"
	"github.com/eshu-hq/eshu-sdk/reducer/conformance"
	"gopkg.in/yaml.v3"
)

const testAccount = "123456789012"

var testObserved = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

func roleARN(name string) string { return "arn:aws:iam::" + testAccount + ":role/" + name }
func userARN(name string) string { return "arn:aws:iam::" + testAccount + ":user/" + name }

func roleUID(name string) string {
	return cloudResourceUID(testAccount, "aws-global", "aws_iam_role", roleARN(name))
}

func userUID(name string) string {
	return cloudResourceUID(testAccount, "aws-global", "aws_iam_user", userARN(name))
}

func resourceFact(kind, arn string) reducer.Fact {
	return reducer.Fact{
		Kind: FactKindResource, SchemaVersion: "1.0.0", StableKey: "res:" + arn, ObservedAt: testObserved,
		Payload: map[string]any{
			"account_id": testAccount, "region": "aws-global", "resource_type": kind,
			"resource_id": arn, "arn": arn,
		},
	}
}

func role(name string) reducer.Fact { return resourceFact("aws_iam_role", roleARN(name)) }
func user(name string) reducer.Fact { return resourceFact("aws_iam_user", userARN(name)) }

// trust says the role named by roleName trusts every principal ARN listed.
func trust(key, roleName string, principals ...string) reducer.Fact {
	list := make([]any, 0, len(principals))
	for _, p := range principals {
		list = append(list, p)
	}
	return reducer.Fact{
		Kind: FactKindPermission, SchemaVersion: "1.0.0", StableKey: "perm:" + key, ObservedAt: testObserved,
		Payload: map[string]any{
			"account_id": testAccount, "region": "aws-global", "principal_arn": roleARN(roleName),
			"policy_source": "trust", "effect": "Allow", "assume_principals": list,
		},
	}
}

func tombstone(f reducer.Fact) reducer.Fact {
	f.Tombstone = true
	return f
}

func loadManifest(t testing.TB) conformance.Manifest {
	t.Helper()
	raw, err := os.ReadFile("manifest.yaml")
	if err != nil {
		t.Fatalf("read manifest.yaml: %v", err)
	}
	var m conformance.Manifest
	if err := yaml.Unmarshal(raw, &m); err != nil {
		t.Fatalf("decode manifest.yaml: %v", err)
	}
	return m
}

func testRequest(t testing.TB, facts ...reducer.Fact) reducer.Request {
	t.Helper()
	m := loadManifest(t)
	return reducer.Request{
		ProtocolVersion: reducer.ProtocolVersionV1Alpha1,
		GrantID:         m.Metadata.ID + "@" + m.Metadata.Version,
		Claim: reducer.Claim{
			ComponentID: m.Metadata.ID, InstanceID: "inst-1", Domain: ClaimDomain,
			Scope: reducer.Scope{ID: "aws:" + testAccount, Kind: "account"}, GenerationID: "gen-1",
			WorkItemID: "work-1", FencingToken: "fence-1", Attempt: 1, Deadline: time.Now().Add(time.Hour),
		},
		Facts:    facts,
		Quotas:   m.Quotas(),
		Contract: m.Contract(),
	}
}

// pair is one emitted edge in a comparable form.
type pair struct {
	Op     reducer.Op
	From   string
	To     string
	Hops   int
	Via    []string
	Source string
}

func reducePairs(t *testing.T, req reducer.Request) []pair {
	t.Helper()
	intents, err := Reduce(context.Background(), req)
	if err != nil {
		t.Fatalf("Reduce: %v", err)
	}
	out := make([]pair, 0, len(intents))
	for _, in := range intents {
		edge, ok := in.(reducer.EdgeIntent)
		if !ok {
			t.Fatalf("unexpected intent type %T", in)
		}
		if edge.RelType != EdgeType || edge.From.Label != "CloudResource" || edge.To.Label != "CloudResource" {
			t.Fatalf("edge surface = %s %s->%s", edge.RelType, edge.From.Label, edge.To.Label)
		}
		p := pair{Op: edge.Op, From: edge.From.Identity["uid"], To: edge.To.Identity["uid"]}
		if edge.Op == reducer.OpUpsert {
			p.Hops = edge.Properties["hop_count"].(int)
			for _, v := range edge.Properties["via"].([]any) {
				p.Via = append(p.Via, v.(string))
			}
			p.Source = edge.Properties["source_principal_kind"].(string)
			if edge.Properties["mechanism"] != "role_chain" {
				t.Fatalf("mechanism = %v", edge.Properties["mechanism"])
			}
		}
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Op != out[j].Op {
			return out[i].Op < out[j].Op
		}
		if out[i].From != out[j].From {
			return out[i].From < out[j].From
		}
		return out[i].To < out[j].To
	})
	return out
}
