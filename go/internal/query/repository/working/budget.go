// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package working

import (
	"bytes"
	"encoding/json"
	"unicode/utf8"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

const (
	// MaxResponseBytes is the hard ceiling on the serialized response body,
	// in either response form. Every response is strictly smaller.
	MaxResponseBytes = 10240
	// fitTargetBytes is the size fitBudget trims the envelope form to. The
	// headroom under MaxResponseBytes absorbs nothing at runtime (the measure
	// is exact); it keeps a margin for a future envelope field.
	fitTargetBytes = 9728
	// maxStringBytes bounds every free-text identifier and name.
	maxStringBytes = 128
	// maxLabelBytes bounds evidence types and environment names.
	maxLabelBytes = 64
)

// truncateBytes cuts s to at most limit bytes on a rune boundary.
func truncateBytes(s string, limit int) (string, bool) {
	if len(s) <= limit {
		return s, false
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut], true
}

// boundStrings truncates every graph-sourced string in resp and records
// whether any string was cut.
func boundStrings(resp *Response) {
	cut := false
	bound := func(s *string, limit int) {
		var c bool
		*s, c = truncateBytes(*s, limit)
		cut = cut || c
	}
	bound(&resp.Repo.ID, maxStringBytes)
	bound(&resp.Repo.Name, maxStringBytes)
	bound(&resp.Repo.RepoSlug, maxStringBytes)
	bound(&resp.Repo.RemoteURL, maxStringBytes)
	for _, section := range []*Section{&resp.GitOpsControllers, &resp.PlatformProviders, &resp.CICDDependencies, &resp.PackageAndTFDeps} {
		for i := range section.Items {
			item := &section.Items[i]
			bound(&item.ID, maxStringBytes)
			bound(&item.Name, maxStringBytes)
			for j := range item.RelationshipTypes {
				bound(&item.RelationshipTypes[j], maxLabelBytes)
			}
			for j := range item.EvidenceTypes {
				bound(&item.EvidenceTypes[j], maxLabelBytes)
			}
		}
	}
	for i := range resp.Environments.Items {
		bound(&resp.Environments.Items[i].Name, maxLabelBytes)
	}
	for i := range resp.ReverseDependentsSample {
		bound(&resp.ReverseDependentsSample[i].ID, maxStringBytes)
		bound(&resp.ReverseDependentsSample[i].Name, maxStringBytes)
	}
	resp.Budget.StringsTruncated = resp.Budget.StringsTruncated || cut
}

// encodedSize returns the byte length querycontract.WriteJSON writes for
// value: the same encoder settings, including the trailing newline.
func encodedSize(value any) (int, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(value); err != nil {
		return 0, err
	}
	return buf.Len(), nil
}

// fitBudget trims list items until the envelope form of the response (the
// larger of the two forms the route writes) fits fitTargetBytes. Each pass
// drops the last item of the longest list and marks it truncated; totals and
// counts are never changed. With every list empty the remaining fields are
// fixed-size or bounded by boundStrings, so the loop always ends under budget.
// It returns the final envelope size.
func fitBudget(resp *Response, truth *querycontract.TruthEnvelope) (int, error) {
	for {
		size, err := encodedSize(querycontract.ResponseEnvelope{Data: resp, Truth: truth})
		if err != nil {
			return 0, err
		}
		if size <= fitTargetBytes || !trimLongestList(resp) {
			return size, nil
		}
		resp.Budget.ByteBudgetTrimmed = true
	}
}

// trimLongestList drops one item from the longest list, preferring the
// reverse-dependent sample, then packages, CI, platform, GitOps, and
// environments on ties. It reports false when every list is empty.
func trimLongestList(resp *Response) bool {
	type list struct {
		n    int
		trim func()
	}
	section := func(s *Section) list {
		return list{n: len(s.Items), trim: func() {
			s.Items = s.Items[:len(s.Items)-1]
			s.Truncated = true
		}}
	}
	lists := []list{
		{n: len(resp.ReverseDependentsSample), trim: func() {
			resp.ReverseDependentsSample = resp.ReverseDependentsSample[:len(resp.ReverseDependentsSample)-1]
		}},
		section(&resp.PackageAndTFDeps),
		section(&resp.CICDDependencies),
		section(&resp.PlatformProviders),
		section(&resp.GitOpsControllers),
		{n: len(resp.Environments.Items), trim: func() {
			resp.Environments.Items = resp.Environments.Items[:len(resp.Environments.Items)-1]
			resp.Environments.Truncated = true
		}},
	}
	var best *list
	for i := range lists {
		if lists[i].n > 0 && (best == nil || lists[i].n > best.n) {
			best = &lists[i]
		}
	}
	if best == nil {
		return false
	}
	best.trim()
	return true
}
