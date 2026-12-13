# crossplane-platform-packages

Minimal B-7 golden-corpus fixture repository exercising Crossplane package OCI
correlation end-to-end (issues #12641, #12665):

- `packages/configuration-install.yaml` declares a `pkg.crossplane.io/v1`
  `Configuration` installing `ghcr.io/acme/crossplane-config-base:v1.0.0`,
  producing a `DEPLOYS_FROM` edge (`CROSSPLANE_PACKAGE_INSTALL`,
  `source_tool=crossplane`) and an `EvidenceArtifact` with
  `matched_value=acme/crossplane-config-base`.
- `crossplane.yaml` declares a `meta.pkg.crossplane.io/v1` `Configuration`
  depending on `ghcr.io/acme/crossplane-config-network`, producing a
  `DEPENDS_ON` edge (`CROSSPLANE_PACKAGE_DEPENDENCY`, `source_tool=crossplane`)
  and an `EvidenceArtifact` with `matched_value=acme/crossplane-config-network`.
- Both files also include an upstream `xpkg.upbound.io/crossplane-contrib/provider-aws`
  reference that is not indexed in the golden corpus and must stay unresolved
  (fail-closed).
