# apicontract/answer

Answer-packet and answer-metadata contract shared by CLI and core reporting
consumers: the evidence-backed response plan attached to an answer so callers
can present its caution level, truth class, and missing evidence without
re-deriving truth.

## What is here

| file | holds |
| --- | --- |
| `packet.go` | `AnswerPacket`, `AnswerPacketInput`, `NewAnswerPacket`, `ClassifyAnswerTruth`, `FreshnessReason`, `FreshnessNextCheckAsRecommendedCall`, `CloneTruthEnvelope` |
| `metadata.go` | `AnswerMetadata`, `AnswerMetadataSchemaVersion`, `AttachAnswerMetadata`, `BuildAnswerMetadata`, `AnswerMetadataFromData`, `AnswerMetadata.WithDefaults` |
| `packet_companion.go` | `AnswerPacketCompanionInput`, `WithAnswerPacketCompanion`, and the code-topic and service-story builders (`CodeTopicAnswerSummary`, `CodeTopicAnswerLimitations`, `CodeTopicEvidenceHandles`, `ServiceStoryAnswerData`) |

`AnswerTruthClass` and its constants stay in the parent `go/internal/apicontract`
(`truth.go`): they are part of the truth vocabulary, and this package maps an
envelope onto them. The class mapping is documented in
`docs/public/reference/answer-packets.md`.

## Dependencies

Inbound: `cmd/eshu`, `internal/apicontract/packet`, `internal/cli/*`
(`assistantguidance`, `hosted`, `investigation`, `servicereport`),
`internal/answerquality`, `internal/answernarration`, and
`internal/serviceintel`.

Outbound: the parent `go/internal/apicontract` and sibling
`go/internal/apicontract/evidence`. The parent must not import this package,
or the import becomes a cycle.

## Telemetry

None. The package builds values in memory and performs no I/O; callers own
their spans and metrics.
