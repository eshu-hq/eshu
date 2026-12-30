// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	sdkconformance "github.com/eshu-hq/eshu-sdk/collector/conformance"
	"github.com/eshu-hq/eshu-sdk/factschema/fixturepack"
	"github.com/eshu-hq/eshu/go/internal/workflow/component"
)

// SDKContract converts a component manifest into its collector SDK contract.
func SDKContract(manifest component.Manifest) (sdkcollector.Contract, error) {
	contract := sdkcollector.Contract{
		ProtocolVersion: manifest.Spec.Runtime.SDKProtocol,
		Facts:           make([]sdkcollector.FactDeclaration, 0, len(manifest.Spec.EmittedFacts)),
	}
	for _, fact := range manifest.Spec.EmittedFacts {
		declaration := sdkcollector.FactDeclaration{
			Kind:             fact.Kind,
			SchemaVersions:   append([]string(nil), fact.SchemaVersions...),
			SourceConfidence: make([]sdkcollector.SourceConfidence, 0, len(fact.SourceConfidence)),
		}
		for _, confidence := range fact.SourceConfidence {
			declaration.SourceConfidence = append(
				declaration.SourceConfidence,
				sdkcollector.SourceConfidence(confidence),
			)
		}
		contract.Facts = append(contract.Facts, declaration)
	}
	if len(contract.Facts) == 0 {
		return sdkcollector.Contract{}, errors.New("component must declare at least one emitted fact family")
	}
	return contract, nil
}

// PayloadSchemasForManifest returns the embedded JSON payload schemas keyed by fact kind for a manifest.
func PayloadSchemasForManifest(manifest component.Manifest) map[string]json.RawMessage {
	var schemas map[string]json.RawMessage
	for _, fact := range manifest.Spec.EmittedFacts {
		if strings.TrimSpace(fact.PayloadSchemaRef) == "" {
			continue
		}
		raw, ok := fixturepack.SchemaFor(fact.PayloadSchemaRef)
		if !ok {
			continue
		}
		if schemas == nil {
			schemas = make(map[string]json.RawMessage)
		}
		schemas[fact.Kind] = append(json.RawMessage(nil), raw...)
	}
	return schemas
}

func (s *Source) validatePayloadSchemas(result sdkcollector.Result) error {
	if len(s.payloadSchemas) == 0 {
		return nil
	}
	if err := sdkconformance.ValidatePayloadSchemas(s.payloadSchemas, result); err != nil {
		return fmt.Errorf("%s: %w", sdkconformance.FindingPayloadSchemaInvalid, err)
	}
	return nil
}
