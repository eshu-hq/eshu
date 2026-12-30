// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownedpackage

import (
	"fmt"
	"regexp"
	"slices"
	"testing"

	packageidentity "github.com/eshu-hq/eshu/go/internal/contract/pkg/identity"
)

// resolverSwiftFeedNames pairs the host/path name the production planner emits
// for a fixture swift location (case-preserved path, no scheme or ".git") with
// the name the OSV SwiftURL export spells for that package. Every value but
// the two github.com/upper rows is a literal from that export, whose 33 names
// are 30 host/path with no scheme and no ".git" and 3 bare package names. The
// two upper rows pin a stored upper-case ".GIT".
var resolverSwiftFeedNames = map[string]string{
	"github.com/apple/swift-nio":         "github.com/apple/swift-nio",
	"github.com/pytorch/executorch":      "github.com/pytorch/executorch",
	"github.com/vapor/vapor":             "github.com/vapor/vapor",
	"github.com/grpc/grpc-swift":         "github.com/grpc/grpc-swift",
	"github.com/marmelroy/zip":           "github.com/marmelroy/Zip",
	"github.com/migueldeicaza/SwiftTerm": "github.com/migueldeicaza/SwiftTerm",
	"github.com/apple/swift-crypto":      "swift-crypto",
	"github.com/emqx/CocoaMQTT":          "CocoaMQTT",
	"github.com/upper/Case":              "github.com/upper/Case",
	"github.com/upper/Mixed":             "github.com/upper/Mixed",
}

var osvSeparatorRun = regexp.MustCompile(`[-_.]+`)

// osvSpelling is how the advisory feed spells a planned name: ASCII-lowered,
// PyPI collapsed to the PEP 503 form, swift from the literal feed table. A
// planned swift name with no table entry returns "", which fails the caller.
func osvSpelling(ecosystem, name string) string {
	if ecosystem == "swift" {
		return resolverSwiftFeedNames[name]
	}
	folded := packageidentity.LowerASCII(name)
	if ecosystem == "pypi" {
		return osvSeparatorRun.ReplaceAllString(folded, "-")
	}
	return folded
}

// resolutionMembers flattens a resolution into comparable members, one per
// target and one per partial lookup, sorted. A duplicate stays in, because the
// resolver promises one target per distinct identity.
func resolutionMembers(resolution Resolution) []string {
	members := make([]string, 0, len(resolution.Targets)+len(resolution.Partial))
	for _, target := range resolution.Targets {
		members = append(members, fmt.Sprintf("target|%s|%s|%s|%s|%s|%d|%d",
			target.Lookup.Ecosystem, target.Lookup.Name, target.Ecosystem, target.EntityName, target.Version,
			target.KeyHashLow24, target.VirtualSlot))
	}
	for _, lookup := range resolution.Partial {
		members = append(members, "partial|"+lookup.Ecosystem+"|"+lookup.Name)
	}
	slices.Sort(members)
	return members
}

// assertResolutionMembers compares a batch with the deduplicated union of its
// single calls, which repeat a lookup per planned version. The batch is not
// deduplicated: a repeated member there is a defect.
func assertResolutionMembers(t *testing.T, label string, got Resolution, want []string) {
	t.Helper()
	slices.Sort(want)
	want = slices.Compact(want)
	if members := resolutionMembers(got); !slices.Equal(members, want) {
		t.Fatalf("%s members differ from the single calls\n got %d: %v\nwant %d: %v", label, len(members), members, len(want), want)
	}
}

func resolvedEntities(resolution Resolution) []string {
	entities := make([]string, 0, len(resolution.Targets))
	for _, target := range resolution.Targets {
		entities = append(entities, target.EntityName+"@"+target.Version)
	}
	slices.Sort(entities)
	return entities
}
