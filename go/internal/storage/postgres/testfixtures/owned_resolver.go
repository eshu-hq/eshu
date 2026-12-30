// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package testfixtures

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

//go:embed testdata/resolver_swift.recorded.json
var resolverSwiftRecordedFixture []byte

// ResolverSwiftPin is one remote source-control pin of a Package.resolved file.
// The identity is what SwiftPM writes there: the location's final path segment,
// lower-cased, with no ".git".
type ResolverSwiftPin struct {
	Location string
	Identity string
	Version  string
}

// ResolverSwiftPins are the pins behind the resolver fixture's swift rows. They
// reach the store only through [ResolverParsedSwiftRows], so the entity name
// and metadata are what the production parser writes, never a hand-written
// spelling.
var ResolverSwiftPins = []ResolverSwiftPin{
	{"https://user:tok@github.com/apple/swift-nio.git?x=1", "swift-nio", "2.0.0"},
	{"https://github.com/pytorch/executorch", "executorch", "0.1.0"},
	{"git@github.com:vapor/vapor.git?ref=main", "vapor", "4.0.0"},
	{"ssh://git@github.com/grpc/grpc-swift.git", "grpc-swift", "1.0.0"},
	{"https://github.com/marmelroy/zip/", "zip", "2.1.0"},
	{"git://github.com/migueldeicaza/SwiftTerm", "swiftterm", "1.0.0"},
	{"https://github.com/apple/swift-crypto.git", "swift-crypto", "3.0.0"},
	{"https://github.com/emqx/CocoaMQTT", "cocoamqtt", "2.1.0"},
	// These identities keep the suffix, so the entity name cannot stand in for
	// the repository key.
	{"https://github.com/upper/Case.GIT", "case.git", "1.0.0"},
	{"https://github.com/upper/Mixed.Git", "mixed.git", "1.0.0"},
}

// ResolverSwiftURLFeedNames is every distinct package name the OSV SwiftURL
// export spells, literally: 30 host/path names and 3 bare ones.
var ResolverSwiftURLFeedNames = []string{
	"CocoaMQTT", "swift-crypto", "swift-nio-http2",
	"github.com/apple/container", "github.com/apple/containerization", "github.com/apple/swift-asn1",
	"github.com/apple/swift-corelibs-foundation", "github.com/apple/swift-nio", "github.com/apple/swift-nio-extras",
	"github.com/apple/swift-nio-http2", "github.com/apple/swift-nio-ssl", "github.com/awslabs/aws-sdk-swift",
	"github.com/beatt83/jose-swift", "github.com/facebook/zstd", "github.com/grpc/grpc-swift",
	"github.com/ibireme/yyjson", "github.com/ionic-team/capacitor-swift-pm", "github.com/marmelroy/Zip",
	"github.com/migueldeicaza/SwiftTerm", "github.com/mongodb/mongo-swift-driver", "github.com/pubnub/swift",
	"github.com/pytorch/executorch", "github.com/shareup/wasm-interpreter-apple", "github.com/sparkle-project/Sparkle",
	"github.com/square/wire", "github.com/swift-otel/swift-otel", "github.com/swift-otel/swift-w3c-trace-context",
	"github.com/swift-server/async-http-client", "github.com/swift-server/swift-prometheus", "github.com/vapor/leaf-kit",
	"github.com/vapor/postgres-nio", "github.com/vapor/vapor", "github.com/weichsel/ZIPFoundation",
}

// ResolverSwiftFeedPins pins one clone URL per host/path feed name, the two
// repositories behind the bare names no host/path name covers, and a fork that
// shares a bare name's final path segment.
func ResolverSwiftFeedPins() []ResolverSwiftPin {
	repositories := []string{"github.com/emqx/CocoaMQTT", "github.com/apple/swift-crypto", "github.com/forker/swift-crypto"}
	for _, name := range ResolverSwiftURLFeedNames {
		if strings.Contains(name, "/") {
			repositories = append(repositories, name)
		}
	}
	pins := make([]ResolverSwiftPin, 0, len(repositories))
	for _, repository := range repositories {
		identity := strings.ToLower(repository[strings.LastIndexByte(repository, '/')+1:])
		pins = append(pins, ResolverSwiftPin{
			Location: "https://" + repository + ".git",
			Identity: identity,
			Version:  "1.0.0",
		})
	}
	return pins
}

// ResolverFixtureRow is one dependency fact of the resolver differential
// fixture.
type ResolverFixtureRow struct {
	Scope      string
	Generation string
	PM         string
	Name       string
	Version    string
	Extra      string // extra entity_metadata JSON members
	Tombstone  bool
}

func (r ResolverFixtureRow) sql(id int) string {
	metadata := fmt.Sprintf(`{"config_kind":"dependency","package_manager":%q,"value":%q,"lockfile":"true"`, r.PM, r.Version)
	if r.Extra != "" {
		metadata += "," + r.Extra
	}
	metadata += "}"
	payload := fmt.Sprintf(`{"entity_type":"Variable","entity_name":%q,"repo_id":%q,"entity_metadata":%s}`, r.Name, r.Scope, metadata)
	return fmt.Sprintf(`('res-%d','%s','%s','content_entity','stable-res-%d','git','git','res-%d','2026-10-28T12:00:00Z',now(),%t,'%s'::jsonb,fact_domain_family('content_entity'))`,
		id, r.Scope, r.Generation, id, id, r.Tombstone, strings.ReplaceAll(payload, "'", "''"))
}

// ResolverParsedSwiftRows marshals pins into a Package.resolved document,
// verifies its sha256 against the eshu-collector-git-satellite recorded fixture
// in testdata/resolver_swift.recorded.json, and returns the satellite-parsed
// rows as fixture rows. Any pin drift or missing row fails the test, because a
// fixture row the parser would never write is the false-green this helper
// exists to prevent.
func ResolverParsedSwiftRows(t *testing.T, scope, generation string, pins []ResolverSwiftPin) []ResolverFixtureRow {
	t.Helper()
	encoded := make([]map[string]any, 0, len(pins))
	for _, pin := range pins {
		encoded = append(encoded, map[string]any{
			"identity": pin.Identity, "kind": "remoteSourceControl", "location": pin.Location,
			"state": map[string]any{"revision": "0", "version": pin.Version},
		})
	}
	document, err := json.Marshal(map[string]any{"version": 2, "pins": encoded})
	if err != nil {
		t.Fatalf("marshal Package.resolved: %v", err)
	}
	sum := sha256.Sum256(document)
	docSHA := hex.EncodeToString(sum[:])

	var bundle struct {
		Fixtures map[string]struct {
			SourceSHA256 string         `json:"source_sha256"`
			Fixture      map[string]any `json:"payload"`
		} `json:"fixtures"`
	}
	if err := json.Unmarshal(resolverSwiftRecordedFixture, &bundle); err != nil {
		t.Fatalf("unmarshal recorded Swift fixture: %v", err)
	}
	var recordedBody map[string]any
	for _, recorded := range bundle.Fixtures {
		if recorded.SourceSHA256 == docSHA {
			recordedBody = recorded.Fixture
			break
		}
	}
	if recordedBody == nil {
		t.Fatalf("no recorded Package.resolved fixture matches sha256 %s; re-record with eshu-collector-git-satellite record -file", docSHA)
	}
	rawParsed, _ := recordedBody["variables"].([]any)
	if len(rawParsed) != len(pins) {
		t.Fatalf("recorded parser wrote %d rows for %d pins: %v", len(rawParsed), len(pins), rawParsed)
	}
	rows := make([]ResolverFixtureRow, 0, len(rawParsed))
	for _, entry := range rawParsed {
		row, ok := entry.(map[string]any)
		if !ok {
			t.Fatalf("recorded variable entry = %T, want map[string]any", entry)
		}
		metadata, err := json.Marshal(map[string]any{
			"source_location":  row["source_location"],
			"package_identity": row["package_identity"],
			"source_namespace": row["source_namespace"],
			"section":          row["section"],
			"lockfile_format":  row["lockfile_format"],
		})
		if err != nil {
			t.Fatalf("marshal metadata: %v", err)
		}
		pm, _ := row["package_manager"].(string)
		name, _ := row["name"].(string)
		version, _ := row["value"].(string)
		rows = append(rows, ResolverFixtureRow{
			Scope:      scope,
			Generation: generation,
			PM:         pm,
			Name:       name,
			Version:    version,
			Extra:      strings.TrimSuffix(strings.TrimPrefix(string(metadata), "{"), "}"),
		})
	}
	return rows
}

// ResolverFixtureRows returns the full owned-package resolver differential
// fixture rows.
func ResolverFixtureRows(t *testing.T) []ResolverFixtureRow {
	t.Helper()
	a := func(pm, name, version, extra string) ResolverFixtureRow {
		return ResolverFixtureRow{Scope: "scope-res-a", Generation: "gen-res-a2", PM: pm, Name: name, Version: version, Extra: extra}
	}
	rows := []ResolverFixtureRow{
		a("npm", "@Scope/Pkg", "1.0.0", ""), // npm scope, mixed-case stored
		a("npm", "left-pad", "1.3.0", ""),
		a("npm", "left-pad", "1.2.0", ""), // a second version is a second target
		a("npm", "CaseNpm", "2.0.0", ""),
		a("pypi", "PyYAML", "6.0.1", ""),
		a("pypi", "Foo_Bar", "1.0.0", ""),  // the feed spells it foo-bar
		a("pypi", "foo__bar", "1.0.1", ""), // a separator run folds onto foo-bar too
		a("pypi", "foo--bar", "1.0.2", ""),
		a("pypi", "foo.bar-baz", "2.0.0", ""),
		a("pypi", "Zope..Interface", "5.0.0", ""),
		a("pypi", "a.b_c-d.e_f-g", "1.0.0", ""), // six mixed separators
		a("pypi", "requests", "2.31.0", ""),
		a("maven", "org.apache:commons", "3.0", ""),
		a("maven", "a.first:hit", "1.0", ""),     // sorts into the first name chunk
		a("gradle", "org.gradle:Lib", "1.0", ""), // alias folds onto maven
		a("sbt", "com.x:plain", "1.0", `"sbt_cross_version":"none"`),
		a("sbt", "com.x:lib", "2.0", `"sbt_cross_version":"binary","sbt_binary_artifact":"com.x:lib_2.13"`),
		// A %% row whose artifact sorts into the last name chunk.
		a("sbt", "z.last:lib", "1.0", `"sbt_cross_version":"binary","sbt_binary_artifact":"z.last:lib_2.13"`),
		a("sbt", "com.x:unknown", "3.0", ""), // no cross version: names nothing
		a("sbt", "com.x:ranged", "[1.0,2.0)", `"sbt_cross_version":"none"`),
		a("go", "github.com/Foo/Bar", "v1.2.3", ""),
		a("gomod", "github.com/foo/bar", "v1.2.3", ""), // case variant, a distinct target
		a("go", "github.com/other/mod", "v0.1.0", ""),
		a("go", "github.com/unprefixed/mod", "1.2.3", ""), // no "v": the planner refuses it
		a("nuget", "Newtonsoft.Json", "13.0.1", ""),
		// The parser never writes these three swift rows. They pin what the
		// resolver does with a row the reader could still return: the first
		// shares an identity with a parsed row, so DISTINCT ON must keep the
		// located one; the planner queries no name for the other two.
		a("swift", "github.com/apple/swift-nio", "2.0.0", ""),
		a("swift", "local.example/tools/local-only", "1.0.0", `"source_location":"file:///tmp/local-only"`),
		a("swift", "local.example/tools/no-location", "1.0.0", ""),
		// The planner queries neither location: a dotless host has no repository
		// key, and a scheme-less "host/path" is a feed spelling. A resolver that
		// matched the raw location would resolve both.
		a("swift", "localhost/a/b", "1.0.0", `"source_location":"https://localhost/a/b"`),
		a("swift", "github.com/x/y", "1.0.0", `"source_location":"github.com/x/y"`),
		a("npm", "lib_${var}", "1.0.0", ""),  // unexpanded variable: the derivation skips it
		a("npm", "range-only", "^1.0.0", ""), // non-exact version: the derivation skips it
		a("npm", "latest-only", "latest", ""),
		a("npm", "mixed-versions", "1.0.0", ""), // one exact row beside one range row
		a("npm", "mixed-versions", "~2.0.0", ""),
		{Scope: "scope-res-a", Generation: "gen-res-a2", PM: "npm", Name: "tombstoned", Version: "1.0.0", Tombstone: true},
		// A superseded generation, a scope with no active generation: neither
		// may ever resolve.
		{Scope: "scope-res-a", Generation: "gen-res-a1", PM: "npm", Name: "stale-only", Version: "9.9.9"},
		{Scope: "scope-res-b", Generation: "gen-res-b1", PM: "npm", Name: "inactive-scope", Version: "1.0.0"},
		{Scope: "scope-res-c", Generation: "gen-res-c1", PM: "npm", Name: "left-pad", Version: "1.3.0"}, // same identity, second repo
	}
	return append(rows, ResolverParsedSwiftRows(t, "scope-res-a", "gen-res-a2", ResolverSwiftPins)...)
}

const resolverFixtureScopes = `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
VALUES ('scope-res-a','repository','git','repo-res-a','git','repository:res-a',now(),now(),'active','gen-res-a2'),
       ('scope-res-b','repository','git','repo-res-b','git','repository:res-b',now(),now(),'active',NULL),
       ('scope-res-c','repository','git','repo-res-c','git','repository:res-c',now(),now(),'active','gen-res-c1');
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
VALUES ('gen-res-a1','scope-res-a','snapshot',now(),now(),'superseded'),
       ('gen-res-a2','scope-res-a','snapshot',now(),now(),'active'),
       ('gen-res-b1','scope-res-b','snapshot',now(),now(),'pending'),
       ('gen-res-c1','scope-res-c','snapshot',now(),now(),'active');
`

// ResolverFixtureSQL returns the full SQL seed for the owned-package resolver
// differential fixture.
func ResolverFixtureSQL(t *testing.T) string {
	t.Helper()
	return ResolverSeedSQL(ResolverFixtureRows(t))
}

// ResolverSeedSQL builds the scope/generation and fact_records INSERT SQL for
// the given fixture rows.
func ResolverSeedSQL(rows []ResolverFixtureRow) string {
	values := make([]string, 0, len(rows))
	for i, row := range rows {
		values = append(values, row.sql(i))
	}
	return resolverFixtureScopes + `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, collector_kind,
    source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
VALUES ` + strings.Join(values, ",\n") + ";"
}
