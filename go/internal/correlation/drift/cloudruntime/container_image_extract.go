// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudruntime

import clouddrift "github.com/eshu-hq/eshu/go/internal/contract/drift/cloud"

// MaxContainerImagesPerResource aliases the Layer 0 container-image bound.
const MaxContainerImagesPerResource = clouddrift.MaxContainerImagesPerResource

// ContainerImageExtractionResult aliases the Layer 0 container-image extraction result.
type ContainerImageExtractionResult = clouddrift.ContainerImageExtractionResult

// ExtractDeclaredContainerImages aliases the Layer 0 Terraform container-image extractor.
var ExtractDeclaredContainerImages = clouddrift.ExtractDeclaredContainerImages

// ExtractObservedContainerImages aliases the Layer 0 AWS container-image extractor.
var ExtractObservedContainerImages = clouddrift.ExtractObservedContainerImages
