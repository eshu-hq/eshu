// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import activefacts "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/active"

const (
	containerImageIdentitySupportFactIDPrefix          = activefacts.ContainerImageIdentitySupportFactIDPrefix
	listCurrentContainerImageIdentitySupportFactsQuery = activefacts.ListCurrentContainerImageIdentitySupportFactsQuery
)

type containerImageIdentitySupportCursor = activefacts.ContainerImageIdentitySupportCursor

var (
	parseContainerImageIdentitySupportCursor    = activefacts.ParseContainerImageIdentitySupportCursor
	compareContainerImageIdentitySupportCursors = activefacts.CompareContainerImageIdentitySupportCursors
	combineDistinctFactStreams                  = activefacts.CombineDistinctFactStreams
)
