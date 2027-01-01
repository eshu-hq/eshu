// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"fmt"
	"io/fs"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/correlation/pack/bundled"
	"github.com/eshu-hq/eshu/go/internal/reducer/rulepack"
)

// rulePackDirEnv opts in an operator directory of digest-pinned rule packs.
const rulePackDirEnv = "ESHU_RULE_PACK_DIR"

// loadRulePacks compiles the first-party bundle plus the optional operator
// directory and registers every pack's domain and worker lane in the reducer
// catalog. It must run before the claim-domain configuration is parsed, so a
// pack domain is accepted there and an unknown domain is still rejected. Any
// schema, digest, grant, or registration failure aborts startup: a pack that
// cannot be trusted is never partially loaded.
func loadRulePacks(getenv func(string) string) ([]rulepack.CompiledPack, error) {
	packs, _, err := loadRulePacksFrom(getenv, bundled.FS)
	return packs, err
}

// loadRulePacksFrom is loadRulePacks over an explicit bundle. The returned undo
// removes the domain registrations it made; only tests call it.
func loadRulePacksFrom(getenv func(string) string, bundle fs.FS) ([]rulepack.CompiledPack, func(), error) {
	packs, err := rulepack.LoadEmbedded(bundle)
	if err != nil {
		return nil, nil, fmt.Errorf("load embedded rule packs: %w", err)
	}
	if dir := strings.TrimSpace(getenv(rulePackDirEnv)); dir != "" {
		external, err := rulepack.LoadExternal(dir)
		if err != nil {
			return nil, nil, fmt.Errorf("load external rule packs from %s: %w", rulePackDirEnv, err)
		}
		packs = append(packs, external...)
	}
	undo, err := rulepack.RegisterDomains(packs)
	if err != nil {
		return nil, nil, err
	}
	return packs, undo, nil
}
