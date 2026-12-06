# testrepo

Throwaway git repositories for the `attestation/lanes` and
`attestation/orders` tests.

## Ownership

Test support only. The package imports `testing`, so no production package may
import it. The base `attestation` package keeps its own unexported helper
because its internal tests cannot import a package that imports `attestation`.

## Contract

- `New` and `NewWith` return a `Repo` on `feat/example`, one commit ahead of
  `main`, with `refs/remotes/origin/main` set.
- `Repo.Git`, `GitIn` and `Command` run git with ambient repository pointers
  removed (`attestation.GitEnv`).
- `Repo.SeedInputs` writes the three review inputs at their default paths.

## Dependencies

`attestation` for `GitEnv`, `DefaultPaths` and `Paths`. Nothing else outside the
standard library.

## Telemetry

None.
