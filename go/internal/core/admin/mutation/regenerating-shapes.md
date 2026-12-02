# Regenerating the shapes

`shapes_generated.go` holds exactly the columns `Operations`,
`AuditAppendGrants`, `CollectorFailureReadGrants`, `SchemaProbeGrants` and
the content probe-shape rows (`contentProbeShapeGrants` in `shapes.go`, the
content-table columns the host library's code reader manifests name) name.
Regenerate it after a
manifest or a migration changes one of them, and on any rebase conflict.
Never edit or hand-merge it:

```bash
cd go
ESHU_POSTGRES_DSN='postgres://USER:PASS@HOST:PORT/postgres?sslmode=disable' \
ESHU_POSTGRES_DISPOSABLE=1 \
go test -count=1 -run TestRelationShapesRegenerateLive ./internal/core/admin/mutation/ -update-shapes
```
