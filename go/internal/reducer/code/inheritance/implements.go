// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package inheritance

import (
	"strings"

	"github.com/eshu-hq/eshu-sdk/runtimecontract/codeprovenance"
	payloadcore "github.com/eshu-hq/eshu/go/internal/reducer/facts/payload"
)

// implementerEntityTypes are the entity types that may implement an interface.
var implementerEntityTypes = map[string]struct{}{
	"Class":  {},
	"Struct": {},
	"Enum":   {},
}

// interfaceLikeEntityTypes are the entity types that can be the target of an
// IMPLEMENTS edge.
var interfaceLikeEntityTypes = map[string]struct{}{
	"Interface": {},
	"Protocol":  {},
}

// inheritancePayloadImplementedInterfaces reads the parser-emitted
// implemented_interfaces metadata that flows through the content-entity snapshot
// (issue #2229). It mirrors inheritancePayloadBases.
func inheritancePayloadImplementedInterfaces(payload map[string]any) []string {
	return payloadcore.SemanticPayloadMetadataStringSlice(payload, "implemented_interfaces")
}

// inheritancePayloadImplementedInterfacesResolutionMethod returns an explicit
// valid provenance method from entity_metadata (such as "scip" from prebuilt
// SCIP relationships) or defaults to MethodDeclared.
func inheritancePayloadImplementedInterfacesResolutionMethod(payload map[string]any) codeprovenance.Method {
	raw := strings.TrimSpace(payloadcore.SemanticPayloadMetadataString(payload, "implemented_interfaces_resolution_method"))
	if raw != "" && codeprovenance.Classified(raw) {
		return raw
	}
	return codeprovenance.MethodDeclared
}

func inheritanceRowWithMethod(
	childEntityID string,
	childEntityType string,
	childPath string,
	parent inheritanceEntityRef,
	repoID string,
	relationshipType string,
	resolutionMethod codeprovenance.Method,
) map[string]any {
	row := declaredInheritanceRow(childEntityID, childEntityType, childPath, parent, repoID, relationshipType)
	row["resolution_method"] = resolutionMethod
	return row
}
