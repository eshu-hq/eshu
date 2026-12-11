# internal/projector/cloudflare

`projector/cloudflare` emits the `DomainCloudflareResourceMaterialization`
reducer intent per scope generation containing any `cloudflare_*` fact kind so
active zones, DNS records, WAF rulesets, tunnels, edge rules, access apps,
logpush jobs, and collection warnings materialize or retract deterministically.

## Exported Surface

- `BuildCloudflareResourceMaterializationReducerIntent` emits one
  `projectorintent.ReducerIntent` targeting
  `reducer.DomainCloudflareResourceMaterialization`.

## Verification

```bash
GOTOOLCHAIN=go1.26.12 go -C go test -race -count=1 ./internal/projector/cloudflare
```
