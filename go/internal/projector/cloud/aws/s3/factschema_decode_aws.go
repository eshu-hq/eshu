// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package s3

import (
	"fmt"

	"github.com/eshu-hq/eshu-sdk/factschema"
	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
	factenvelope "github.com/eshu-hq/eshu/go/internal/facts/envelope"
)

// This file holds this family's decode wrapper for the s3_bucket_posture fact
// kind, named factschema_decode_aws.go to match the repo-wide convention
// (root's go/internal/projector/factschema_decode_aws.go,
// go/internal/projector/cloud/aws/ec2/factschema_decode_aws.go,
// go/internal/reducer/facts/schema/factschema_decode.go) so the payload-usage manifest gate
// (scripts/verify-payload-usage-manifest.sh, issue #4573) discovers it: that
// gate globs factschema_decode*.go files and AST-scans each function body for
// a factschema.FactKindXxx reference to recognize it as a decode seam.

// decodeS3BucketPosture decodes one s3_bucket_posture envelope into the typed
// awsv1.S3BucketPosture struct through the contracts seam. This family package
// keeps its own decode call rather than importing root projector's classified-
// decode wrapper (root's factschema_decode_aws.go): sharing it would require
// this package to import root, which root already imports to dispatch to this
// package — an import cycle. The sole caller
// (BuildLogsToMaterializationReducerIntent) only checks err != nil and
// discards the wrapped error's classification, so this direct
// factschema.DecodeS3BucketPosture call plus fact-kind-labeled wrapping is
// behavior-identical to the classified call for that check. This mirrors the
// ec2 child package's own independent decodeEC2InstancePosture copy.
func decodeS3BucketPosture(env facts.Envelope) (awsv1.S3BucketPosture, error) {
	posture, err := factschema.DecodeS3BucketPosture(factenvelope.FactSchemaFromInternal(env))
	if err != nil {
		return awsv1.S3BucketPosture{}, fmt.Errorf("decode %s payload: %w", factschema.FactKindS3BucketPosture, err)
	}
	return posture, nil
}

func decodeS3LogsToAWSResource(env facts.Envelope) (awsv1.Resource, error) {
	resource, err := factschema.DecodeAWSResource(factenvelope.FactSchemaFromInternal(env))
	if err != nil {
		return awsv1.Resource{}, fmt.Errorf("decode %s payload: %w", factschema.FactKindAWSResource, err)
	}
	return resource, nil
}

func decodeS3LogsToAWSRelationship(env facts.Envelope) (awsv1.Relationship, error) {
	rel, err := factschema.DecodeAWSRelationship(factenvelope.FactSchemaFromInternal(env))
	if err != nil {
		return awsv1.Relationship{}, fmt.Errorf("decode %s payload: %w", factschema.FactKindAWSRelationship, err)
	}
	return rel, nil
}
