// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package canonical

import (
	"strings"

	"github.com/eshu-hq/eshu/go/internal/content"
)

// crossplaneFixtureExcludedLabels names the Crossplane entity labels whose
// test-fixture and Kustomize patch rows the canonical builder must not
// project (#13461); see crossplanepath.IsExcludedPath.
var crossplaneFixtureExcludedLabels = map[string]struct{}{
	"CrossplaneComposition": {},
	"CrossplaneXRD":         {},
}

var canonicalNamePathLineEntityLabels = map[string]struct{}{
	"Annotation":              {},
	"ArgoCDApplication":       {},
	"ArgoCDApplicationSet":    {},
	"AtlantisProject":         {},
	"AtlantisWorkflow":        {},
	"Class":                   {},
	"CloudFormationCondition": {},
	"CloudFormationExport":    {},
	"CloudFormationImport":    {},
	"CloudFormationOutput":    {},
	"CloudFormationParameter": {},
	"CloudFormationResource":  {},
	"CrossplaneComposition":   {},
	"CrossplaneXRD":           {},
	"Enum":                    {},
	"Function":                {},
	"GitlabJob":               {},
	"GitlabPipeline":          {},
	"Interface":               {},
	"Macro":                   {},
	"PagerDutyDeclaration":    {},
	"Property":                {},
	"Record":                  {},
	"Struct":                  {},
	"TerraformBackend":        {},
	"TerraformBlock":          {},
	"TerraformCheck":          {},
	"TerraformDataSource":     {},
	"TerraformImport":         {},
	"TerraformLocal":          {},
	"TerraformLockProvider":   {},
	"TerraformMovedBlock":     {},
	"TerraformOutput":         {},
	"TerraformProvider":       {},
	"TerraformRemovedBlock":   {},
	"TerraformResource":       {},
	"TerraformVariable":       {},
	"TerragruntDependency":    {},
	"TerragruntInput":         {},
	"TerragruntLocal":         {},
	"Trait":                   {},
	"TypeAnnotation":          {},
	"Union":                   {},
}

func canonicalGraphEntityID(
	label string,
	repoID string,
	relativePath string,
	entityType string,
	entityName string,
	startLine int,
	incomingID string,
) string {
	if _, ok := canonicalNamePathLineEntityLabels[label]; ok {
		return content.CanonicalEntityID(repoID, relativePath, entityType, entityName, startLine)
	}
	if strings.TrimSpace(incomingID) != "" {
		return incomingID
	}
	return content.CanonicalEntityID(repoID, relativePath, entityType, entityName, startLine)
}

func canonicalEntityDedupKey(entity EntityRow) string {
	return entity.Label + "\x00" + entity.EntityID
}
