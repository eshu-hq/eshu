# annotation: contributor notes

- Every tool that reaches `ApplyReadOnly` must only read. A writing tool needs
  its own hints and a test that names it.
- Keep the package a leaf: it imports only `internal/mcp/contract/tool`, so
  both `internal/mcp` and `internal/mcp/router` can use it.
- Do not set `OutputSchema` while the `dual` result shape can omit
  `structuredContent`; see `TestNoToolAdvertisesOutputSchema` in the parent.
