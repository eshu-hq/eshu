# Rule-Pack Starter (`correlation-pack/v1`)

Copy this directory to write, prove, and deploy a declarative Eshu correlation
rule pack without modifying Go code in Eshu core.

A rule pack is a pure YAML or JSON document (`api_version: correlation-pack/v1`)
that joins facts in process under hard bounds and proposes graph intents. The
reducer checks grants, routes every decision through core admission, and runs
generic graph writers on your behalf.

## Layout

| File | Purpose |
| --- | --- |
| `manifest.yaml` | Binds each pack file to a digest pin, reducer domain, worker lane, readiness gate, and graph grants (`api_version: rule-pack-manifest/v1`). |
| `packs/example.yaml` | Working starter pack correlating `s3_bucket_posture` logging targets to `aws_resource` S3 buckets to emit `LOGS_TO` edges. |
| `testdata/corpus.yaml` | Positive, negative, ambiguous, and retraction cases for the six-cell conformance suite. |
| `testdata/facts.yaml` | Sample fact list for quick offline diffs with `eshu pack diff`. |

Both `manifest.yaml` and `packs/example.yaml` carry `# yaml-language-server: $schema=...`
headers pointing to `specs/schemas/rule-pack-manifest.v1.schema.json` and
`specs/schemas/correlation-pack.v1.schema.json` for editor autocompletion and
inline validation (VS Code YAML extension, JetBrains IDEs, and Neovim `yamlls`).

## 5-minute workflow

### 1. Copy and customize the starter

Copy `templates/rule-pack/` into a working directory, rename the pack file and
`metadata.name`, and choose a unique `domain` (`[a-z][a-z0-9_]{2,63}`) that
does not collide with built-in reducer domains:

```bash
cp -r templates/rule-pack ./my-rule-packs
cd my-rule-packs
```

Keep every limit set inside `limits` (packs may lower a hard cap, never raise
it) and keep `truth_ceiling` at `derived`, `partial`, or `fallback` (`exact` is
reserved for authoritative core evidence).

### 2. Validate offline (`eshu pack validate`)

Decode the pack, check all structural bounds and expression references, print
its canonical `sha256:` digest, and verify manifest wiring and grants:

```bash
eshu pack validate packs/example.yaml --manifest manifest.yaml
```

You can also validate a whole pack directory at once:

```bash
eshu pack validate . --json
```

Whenever you edit a pack document, copy the printed `sha256:<hex>` digest into
the matching `digest:` field in `manifest.yaml`. External packs without an
exact digest pin fail closed at startup.

### 3. Run the six-cell conformance suite (`eshu pack test`)

Prove positive admission, negative suppression, ambiguous abstention,
order-independent determinism, and tombstone retraction offline with zero
containers or databases:

```bash
eshu pack test packs/example.yaml --fixtures testdata/corpus.yaml
```

To inspect the six cell names or shard the run in CI:

```bash
eshu pack test --list-cells
eshu pack test packs/example.yaml --fixtures testdata/corpus.yaml --shard 1/2 --json
```

Inside a checkout of `eshu-hq/eshu`, you can run the same suite through the
core conformance tool (which also drives Eshu's generic Cypher writers against
an in-memory recorder on retraction cases):

```bash
cd go/tools
go run ./cmd/eshu-conformance correlation-dsl \
  -pack ../../templates/rule-pack/packs/example.yaml \
  -fixtures ../../templates/rule-pack/testdata/corpus.yaml
```

### 4. Preview intent changes (`eshu pack diff`)

Compare a candidate pack against sample facts offline before rolling it out, or
diff a modified pack against a baseline version:

```bash
eshu pack diff packs/example.yaml --facts testdata/facts.yaml
eshu pack diff packs/example-v2.yaml --baseline packs/example.yaml --facts testdata/facts.yaml --json
```

To preview a pack against live indexed facts without writing to Neo4j, pass
`--service-url` (or your configured `--profile`) instead of `--facts`.

### 5. Deploy with `ESHU_RULE_PACK_DIR`

Mount your pack directory into `eshu-reducer` as a read-only directory (for
example, a Kubernetes ConfigMap volume or bind mount) and point the reducer at
it:

```bash
export ESHU_RULE_PACK_DIR=/etc/eshu/rule-packs
```

On startup, `eshu-reducer` reads `manifest.yaml` and every listed pack file
through an `os.Root` confined to `ESHU_RULE_PACK_DIR` and fails closed on:

- missing or mismatched `sha256:` digest pins
- unknown worker lanes, readiness keyspaces, or readiness phases
- undeclared or unregistered graph labels, edge types, or identity keys
- symlinks, path traversal outside the directory, or files larger than 1 MiB
- `adopt_legacy_owner` or `adopt_unowned_stub_labels` (reserved for embedded
  first-party packs)

Add your new domain to the matching worker lane's `ESHU_REDUCER_CLAIM_DOMAINS`
list (or Helm chart lane domains) so reducer workers claim its work items.

## Related documentation

- [Correlation Pack Authoring](../../docs/public/guides/correlation-pack-authoring.md)
- [Extend Eshu And SDK Compatibility](../../docs/public/extend/index.md)
- [Reducer Plugin Authoring](../../docs/public/guides/reducer-plugin-authoring.md) (for Tier-3 iterative or fixpoint logic)
