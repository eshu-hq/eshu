module github.com/eshu-hq/eshu/examples/collector-extensions/scorecard

go 1.26.5

require (
	github.com/eshu-hq/eshu/sdk/go/collector v0.0.0
	github.com/eshu-hq/eshu/sdk/go/factschema v0.0.0
	gopkg.in/yaml.v3 v3.0.1
)

// Both replace directives are legacy monorepo CI wiring so this example builds
// offline against the in-tree sdk/go/* packages on the current branch. External
// collectors must NOT copy these legacy paths or replace lines; import the
// canonical GA modules from eshu-hq/eshu-sdk directly, e.g.:
//   require github.com/eshu-hq/eshu-sdk/collector v0.2.0
//   require github.com/eshu-hq/eshu-sdk/factschema v0.1.0
// where the factschema version is also the fixture-pack pin. See
// README.md ("Pinning story") and docs/public/extend/sdk-compatibility.md
// for the current GA versions.
replace github.com/eshu-hq/eshu/sdk/go/collector => ../../../sdk/go/collector

replace github.com/eshu-hq/eshu/sdk/go/factschema => ../../../sdk/go/factschema
