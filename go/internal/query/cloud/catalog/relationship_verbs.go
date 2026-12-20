// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package catalog

import (
	"slices"
	"strings"
)

var (
	awsRelationshipVerbsAll = slices.Concat(awsRelationshipVerbsA, awsRelationshipVerbsB)

	awsRelationshipVerbByUpper = func() map[string]string {
		index := make(map[string]string, len(awsRelationshipVerbsAll))
		for _, verb := range awsRelationshipVerbsAll {
			index[strings.ToUpper(verb)] = verb
		}
		return index
	}()
)

// LookupAWSRelationshipVerb resolves verb case-insensitively against the
// closed AWS_* topology relationship catalog and returns the canonical
// mixed-case graph token when present.
func LookupAWSRelationshipVerb(verb string) (string, bool) {
	canonical, ok := awsRelationshipVerbByUpper[strings.ToUpper(strings.TrimSpace(verb))]
	return canonical, ok
}
