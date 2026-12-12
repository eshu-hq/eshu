# AGENTS.md: internal/storage/postgres/deadclient

- Read `README.md` and `doc.go` first.
- The settings go out as startup parameters. Do not replace them with `SET`
  statements: that adds a round trip per connection and overrides DSN values.
- Do not add `transaction_timeout` here. It does not exist before PostgreSQL 17
  and it ends legitimate long transactions.
- A new pool open site that runs transactions must apply the bound.
