// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package schemadecode

import (
	"github.com/eshu-hq/eshu-sdk/factschema"
	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	azurev1 "github.com/eshu-hq/eshu-sdk/factschema/azure/v1"
	gcpv1 "github.com/eshu-hq/eshu-sdk/factschema/gcp/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
)

// DecodeAWSDNSRecord decodes one aws_dns_record envelope into awsv1.DNSRecord
// through the contracts seam, returning a self-classifying *factDecodeError
// when the payload is missing a required field or otherwise malformed.
func DecodeAWSDNSRecord(env facts.Envelope) (awsv1.DNSRecord, error) {
	record, err := factschema.DecodeAWSDNSRecord(FactschemaEnvelope(env))
	if err != nil {
		return awsv1.DNSRecord{}, factdecode.NewFactDecodeError(factschema.FactKindAWSDNSRecord, err)
	}
	return record, nil
}

// DecodeGCPDNSRecord decodes one gcp_dns_record envelope into gcpv1.DNSRecord
// through the contracts seam, returning a self-classifying *factDecodeError
// when the payload is missing a required field or otherwise malformed.
func DecodeGCPDNSRecord(env facts.Envelope) (gcpv1.DNSRecord, error) {
	record, err := factschema.DecodeGCPDNSRecord(FactschemaEnvelope(env))
	if err != nil {
		return gcpv1.DNSRecord{}, factdecode.NewFactDecodeError(factschema.FactKindGCPDNSRecord, err)
	}
	return record, nil
}

// DecodeAzureDNSRecord decodes one azure_dns_record envelope into azurev1.DNSRecord
// through the contracts seam, returning a self-classifying *factDecodeError
// when the payload is missing a required field or otherwise malformed.
func DecodeAzureDNSRecord(env facts.Envelope) (azurev1.DNSRecord, error) {
	record, err := factschema.DecodeAzureDNSRecord(FactschemaEnvelope(env))
	if err != nil {
		return azurev1.DNSRecord{}, factdecode.NewFactDecodeError(factschema.FactKindAzureDNSRecord, err)
	}
	return record, nil
}
