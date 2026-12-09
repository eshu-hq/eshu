// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package nolintseed

func Bad() {} //nolint:errcheck // no issue reference here // want `//nolint directive must cite an issue`

//nolint:errcheck // tracked in #12384
func Good() {}

// nolint:errcheck // no issue reference here // want `//nolint directive must cite an issue`
func BadSpaced() {}

// nolint/errcheck // no issue reference here // want `//nolint directive must cite an issue`
func BadSlash() {}

// nolint:errcheck // tracked in #12384
func GoodSpaced() {}

// nolint/errcheck // tracked in #12384
func GoodSlash() {}

func TrailingSpacedBad() {} // nolint:errcheck // no issue reference here // want `//nolint directive must cite an issue`

func TrailingSlashBad() {} //nolint/errcheck // no issue reference here // want `//nolint directive must cite an issue`

func TrailingSpacedGood() {} // nolint:errcheck // tracked in #12384

func TrailingSlashGood() {} //nolint/errcheck // tracked in #12384
