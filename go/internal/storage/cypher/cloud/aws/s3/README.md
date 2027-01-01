# Cloud AWS S3 writers

AWS S3 internet-exposure posture node writer
(`internet_exposure_node_writer.go`). S3 external-principal grants and S3
`LOGS_TO` edges write through `storage/cypher/generic` via declarative
correlation rule packs.

## Consumers

- `go/cmd/reducer` constructs the S3 internet-exposure writer directly.
