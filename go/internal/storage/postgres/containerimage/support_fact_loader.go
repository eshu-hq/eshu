// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package containerimage

import activefacts "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/active"

const (
	// SupportFactIDPrefix is the namespace prefix on every canonical
	// container-image identity support fact_id.
	SupportFactIDPrefix = activefacts.ContainerImageIdentitySupportFactIDPrefix
	// ListCurrentSupportFactsQuery pages canonical container-image identity
	// support facts through the bounded SQL function.
	ListCurrentSupportFactsQuery = activefacts.ListCurrentContainerImageIdentitySupportFactsQuery
)

var (
	parseContainerImageIdentitySupportCursor    = activefacts.ParseContainerImageIdentitySupportCursor
	compareContainerImageIdentitySupportCursors = activefacts.CompareContainerImageIdentitySupportCursors
	combineDistinctFactStreams                  = activefacts.CombineDistinctFactStreams
)
