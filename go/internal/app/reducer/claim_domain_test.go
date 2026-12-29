// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/app/reducer/maintenance"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

// loadReducerClaimDomain parses a single reducer claim domain from the
// environment. Test-only: production wiring reads the plural
// loadReducerClaimDomains, so the singular contract lives with its tests.
func loadReducerClaimDomain(getenv func(string) string) (reducercontract.Domain, error) {
	domains, err := maintenance.LoadClaimDomains(getenv)
	if err != nil {
		return "", err
	}
	if len(domains) == 0 {
		return "", nil
	}
	if len(domains) > 1 {
		return "", fmt.Errorf("%s supports exactly one reducer domain; set %s for multiple domains and wire the plural claim-domain configuration", maintenance.ReducerClaimDomainEnv, maintenance.ReducerClaimDomainsEnv)
	}
	return domains[0], nil
}
