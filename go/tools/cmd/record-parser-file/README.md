# record-parser-file

Records one source file with a pinned `eshu-parser` helper (`eshu-parse-one`)
and writes a portable fixture for relationship discovery tests.

## Why this exists

Core relationship tests must stay CGO-free, so they cannot import
`eshu-parser`. They load checked-in parser payloads instead. Those payloads
must come from a real parser run, carry provenance (`eshu-parser` version and
commit), and must not embed the recording machine's temporary directory.

## Ownership

This command owns recording only. Tests load the fixtures; production
discovery never invokes the parser.

## Usage

```bash
cd go/tools && go run ./cmd/record-parser-file \
  -parser-bin /path/to/eshu-parse-one \
  -path Chart.yaml \
  -source /path/to/Chart.yaml \
  -out ../internal/relationships/testdata/recorded/parse_deadbeef.fixture.json \
  -parser-version 0.5.0 \
  -parser-commit d8dc9f4c
```

`-path` is the repository-relative path the parser sees. `-source` is the
file body on disk. Parse failures exit non-zero; the command never writes a
partial fixture.
