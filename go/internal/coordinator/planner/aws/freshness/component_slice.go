// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package freshness

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	secfinding "github.com/eshu-hq/eshu/go/internal/security/finding"
)

// ServiceSliceError reports an AWS component activation whose host scope slice
// is dedicated to one service while its target_scopes allow others.
type ServiceSliceError struct {
	// Slice is the 4th part of host.scope.id as declared.
	Slice string
	// Service is the canonical service the slice is dedicated to.
	Service string
	// Foreign holds the allowed_services that are not Service, sorted.
	Foreign []string
}

// Error names the slice, the services that do not belong on it, and the fix.
func (e *ServiceSliceError) Error() string {
	return fmt.Sprintf(
		"slice %q is dedicated to %s but target_scopes allowed_services also lists %s: limit allowed_services to %s, or rename the slice to a multi-service label such as core",
		e.Slice, e.Service, strings.Join(e.Foreign, ", "), e.Service,
	)
}

// CheckServiceSlice returns a *ServiceSliceError when slice is dedicated to one
// service (secfinding.DedicatedServiceSlice) and any target_scopes entry of
// componentConfig allows another. The cloud security finding pass reads such a
// shard as that one service (eshu-hq/eshu#12543). On a dedicated slice a block
// that ParseComponentTargetScopes rejects, including an absent one, returns an
// error wrapping ErrInvalidComponentTargetScopes: the services cannot be
// verified, so the slice does not pass. A multi-service slice is not checked.
func CheckServiceSlice(slice string, componentConfig json.RawMessage) error {
	service := secfinding.DedicatedServiceSlice(slice)
	if service == "" {
		return nil
	}
	targets, err := ParseComponentTargetScopes(componentConfig)
	if err != nil {
		return fmt.Errorf(
			"slice %q is dedicated to %s but its allowed_services cannot be verified, set target_scopes with allowed_services limited to %s: %w",
			slice, service, service, err,
		)
	}
	var foreign []string
	for _, target := range targets {
		for _, allowed := range target.AllowedServices {
			if secfinding.DedicatedServiceSlice(allowed) != service {
				foreign = append(foreign, allowed)
			}
		}
	}
	if len(foreign) == 0 {
		return nil
	}
	slices.Sort(foreign)
	return &ServiceSliceError{Slice: slice, Service: service, Foreign: slices.Compact(foreign)}
}
