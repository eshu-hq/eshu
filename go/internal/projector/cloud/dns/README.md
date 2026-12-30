# Cloud DNS projector intents (`projector/cloud/dns`)

`projector/cloud/dns` emits the `DomainDNSRecordMaterialization` reducer intent per scope generation containing multi-cloud DNS record or zone inventory facts.

## Purpose and ownership boundary

Owns intent-trigger matching across `aws_dns_record`, `gcp_dns_record`, `azure_dns_record`, `cloudflare_dns_record`, and hosted DNS zone fallback resources (`aws_route53_hosted_zone`, `dns.googleapis.com/ManagedZone`, Azure DNS zones, `cloudflare_zone`) so generations where all DNS records disappear still reconcile and retract stale state.

## Exported surface

- `BuildDNSRecordMaterializationReducerIntent` emits one `projectorintent.ReducerIntent` targeting `reducer.DomainDNSRecordMaterialization`.

## Dependencies

Depends on `internal/facts/envelope`, `internal/facts`, `internal/facts/cloud`, `internal/projector/intent`, and `internal/reducer`.

## Telemetry

`No-Observability-Change`: relies on runtime projector enqueue counters (`eshu_dp_reducer_intents_enqueued_total`) and duration histograms (`eshu_dp_projector_run_duration_seconds`).

## Verification

Run `GOTOOLCHAIN=go1.26.12 go -C go test -race -count=1 ./internal/projector/cloud/dns/...`.
