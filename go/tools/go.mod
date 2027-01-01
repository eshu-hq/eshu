module github.com/eshu-hq/eshu/go/tools

go 1.26.12

require (
	github.com/aws/aws-sdk-go-v2 v1.51.3
	github.com/aws/aws-sdk-go-v2/credentials v1.22.4
	github.com/aws/aws-sdk-go-v2/service/sts v1.57.4
	github.com/eshu-hq/eshu-sdk/collector v0.6.1
	github.com/eshu-hq/eshu-sdk/factschema v0.4.0
	github.com/eshu-hq/eshu-sdk/parsercontract v0.1.0
	github.com/eshu-hq/eshu-sdk/rulepack v0.1.0
	github.com/eshu-hq/eshu-sdk/runtimecontract v0.6.1
	github.com/eshu-hq/eshu-sdk/wirecontract v0.3.1
	github.com/eshu-hq/eshu/go v0.0.0
	github.com/jackc/pgx/v5 v5.14.0
	github.com/neo4j/neo4j-go-driver/v5 v5.28.7
	go.opentelemetry.io/otel v1.48.0
	go.opentelemetry.io/otel/metric v1.48.0
	go.opentelemetry.io/otel/sdk/metric v1.48.0
	golang.org/x/mod v0.44.0
	golang.org/x/tools v0.54.0
	gopkg.in/yaml.v3 v3.0.1
	sigs.k8s.io/yaml v1.6.0
)

require (
	github.com/agext/levenshtein v1.2.1 // indirect
	github.com/apparentlymart/go-textseg/v15 v15.0.0 // indirect
	github.com/apparentlymart/go-textseg/v17 v17.0.1 // indirect
	github.com/aws/aws-sdk-go-v2/internal/configsources v1.5.21 // indirect
	github.com/aws/aws-sdk-go-v2/internal/endpoints/v2 v2.8.21 // indirect
	github.com/aws/aws-sdk-go-v2/internal/v4a v1.5.21 // indirect
	github.com/aws/aws-sdk-go-v2/service/internal/accept-encoding v1.13.33 // indirect
	github.com/aws/aws-sdk-go-v2/service/internal/presigned-url v1.14.21 // indirect
	github.com/aws/smithy-go v1.33.0 // indirect
	github.com/beorn7/perks v1.0.1 // indirect
	github.com/cenkalti/backoff/v7 v7.0.3 // indirect
	github.com/cespare/xxhash/v2 v2.3.0 // indirect
	github.com/eshu-hq/eshu-sdk/otel v0.1.0 // indirect
	github.com/eshu-hq/eshu-sdk/registry v0.1.0 // indirect
	github.com/eshu-hq/eshu-sdk/terraformschema v0.1.0 // indirect
	github.com/eshu-hq/eshu-sdk/workflowv1 v0.1.1 // indirect
	github.com/felixge/httpsnoop v1.1.0 // indirect
	github.com/go-logr/logr v1.4.4 // indirect
	github.com/go-logr/stdr v1.2.2 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/grpc-ecosystem/grpc-gateway/v2 v2.34.0 // indirect
	github.com/hashicorp/hcl/v2 v2.26.0 // indirect
	github.com/jackc/pgpassfile v1.0.0 // indirect
	github.com/jackc/pgservicefile v0.0.0-20240606120523-5a60cdf6a761 // indirect
	github.com/jackc/puddle/v2 v2.2.4 // indirect
	github.com/kr/text v0.2.0 // indirect
	github.com/mitchellh/go-wordwrap v1.0.1 // indirect
	github.com/munnerz/goautoneg v0.0.0-20191010083416-a7dc8b61c822 // indirect
	github.com/pandatix/go-abnf v0.5.5 // indirect
	github.com/pelletier/go-toml/v2 v2.4.3 // indirect
	github.com/prometheus/client_golang v1.25.0 // indirect
	github.com/prometheus/client_model v0.6.3 // indirect
	github.com/prometheus/common v0.75.0 // indirect
	github.com/prometheus/otlptranslator v1.0.0 // indirect
	github.com/prometheus/procfs v0.23.0 // indirect
	github.com/zclconf/go-cty v1.20.1 // indirect
	go.opentelemetry.io/auto/sdk v1.2.2 // indirect
	go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp v0.73.0 // indirect
	go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetricgrpc v1.48.0 // indirect
	go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp v1.48.0 // indirect
	go.opentelemetry.io/otel/exporters/otlp/otlptrace v1.48.0 // indirect
	go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc v1.48.0 // indirect
	go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp v1.48.0 // indirect
	go.opentelemetry.io/otel/exporters/prometheus v0.70.0 // indirect
	go.opentelemetry.io/otel/log v1.48.0 // indirect
	go.opentelemetry.io/otel/sdk v1.48.0 // indirect
	go.opentelemetry.io/otel/trace v1.48.0 // indirect
	go.opentelemetry.io/proto/otlp v1.12.0 // indirect
	go.opentelemetry.io/proto/slim/otlp v1.11.1 // indirect
	go.yaml.in/yaml/v2 v2.4.5 // indirect
	golang.org/x/crypto v0.62.0 // indirect
	golang.org/x/net v0.65.0 // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/sys v0.51.0 // indirect
	golang.org/x/text v0.45.0 // indirect
	google.golang.org/genproto/googleapis/api v0.0.0-20261208174415-ec42e8b014cb // indirect
	google.golang.org/genproto/googleapis/rpc v0.0.0-20261208174415-ec42e8b014cb // indirect
	google.golang.org/grpc v1.86.0 // indirect
	google.golang.org/protobuf v1.36.12 // indirect
)

replace github.com/eshu-hq/eshu/go => ../
