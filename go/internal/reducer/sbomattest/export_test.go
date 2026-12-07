// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package sbomattest

// SSMHostAttachmentLoaderForTest exposes the unexported cross-scope SSM
// host reader interface the handler reaches through a runtime type
// assertion, so sbomattest_test can assert at compile time that the
// production reader still satisfies it.
type SSMHostAttachmentLoaderForTest = ssmHostAttachmentLoader
