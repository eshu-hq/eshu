// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package schedule

import schedulecontract "github.com/eshu-hq/eshu/go/internal/contract/schedule"

// ScanIntervalConfigKey aliases the Layer 0 configuration field key.
const ScanIntervalConfigKey = schedulecontract.ScanIntervalConfigKey

// ParseScanInterval aliases the Layer 0 scan-interval decoder.
var ParseScanInterval = schedulecontract.ParseScanInterval

// ParseScanIntervalValue aliases the Layer 0 scan-interval value decoder.
var ParseScanIntervalValue = schedulecontract.ParseScanIntervalValue

var jsonTypeName = schedulecontract.JSONTypeName
