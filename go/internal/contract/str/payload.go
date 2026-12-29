// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package str

import (
	"fmt"
	"strings"
)

// PayloadStr renders payload[key] as a trimmed string, returning "" for an
// absent key. A value that renders as the literal "<nil>" is also reported as
// "", which is what distinguishes it from a raw fmt.Sprint rendering.
func PayloadStr(payload map[string]any, key string) string {
	val, ok := payload[key]
	if !ok {
		return ""
	}
	s := strings.TrimSpace(fmt.Sprint(val))
	if s == "<nil>" {
		return ""
	}
	return s
}
