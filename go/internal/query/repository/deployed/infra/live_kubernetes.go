// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package infra

import (
	"context"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	k8squery "github.com/eshu-hq/eshu/go/internal/query/kubernetes"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// PartialReasonLiveKubernetesReadFailed marks a response whose live_kubernetes
// section could not be read; the graph trace in the same response is whole.
const PartialReasonLiveKubernetesReadFailed = "live_kubernetes_read_failed"

// liveKubernetesSection reads the bounded live Kubernetes objects the
// repository deploys. A read failure is recorded on span and reported through
// the returned partial reason; it never fails the graph trace.
func liveKubernetesSection(
	ctx context.Context,
	span trace.Span,
	enricher k8squery.LiveEnricher,
	repoID string,
	access querycontract.RepositoryAccessFilter,
) (section k8squery.LiveSection, partialReason string) {
	section, err := enricher.ForRepository(ctx, repoID, k8squery.GrantFromAccess(access))
	span.SetAttributes(
		attribute.String("eshu.live_kubernetes.status", string(section.Status)),
		attribute.Int("eshu.live_kubernetes.objects", section.Count),
	)
	if err != nil {
		span.RecordError(err)
		return section, PartialReasonLiveKubernetesReadFailed
	}
	return section, ""
}
