# jsonnum (internal)

Module-internal helper providing exact RFC 8259 JSON number grammar validation
(`Valid`) and bounded signed-integer parsing (`ParseInteger`) for
`github.com/eshu-hq/eshu/sdk/go/factschema`.

## Ownership boundary

This package owns only RFC 8259 JSON number scanning and exact signed-integer
conversion. It has no external dependencies (Go standard library `fmt`, `math`,
`strconv` only) and is shared by:

- `factschema` (`decode_map_numbers.go`) for `json.Number` integer and float64
  coercion in the map decoder.
- `factschema/aws/v1` (`attribute_shapes_attack_surface.go`) for `json.Number`
  int64 decoding in nested AWS attribute shapes.

## Guarantees

- Enforces the full RFC 8259 JSON number grammar (rejects leading `+`, leading
  zeros such as `01` or `-01`, missing digits around `.` or `e`/`E`, whitespace,
  and malformed suffixes even after exponent saturation).
- Converts exact integral JSON decimals (including scientific notation and `-0`)
  into signed integers of width `bits` (`1..64`) without float64 rounding or
  memory allocation proportional to token length.
- Returns short, bounded errors (`invalid JSON number`,
  `non-integral JSON number`, `JSON number out of int<bits> range`) without
  echoing arbitrary-length input tokens.
