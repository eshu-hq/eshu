# postgres/aws/cloud

Postgres read adapters for AWS reducer cross-scope joins:

| Type | Port Implemented | Purpose |
|---|---|---|
| `RelationshipTargetStore` | `cloudjoin.SiblingTargetLoader` | Loads active `aws_resource` target facts matching ARNs, `resource_id`s, or `correlation_anchors` from committed sibling scopes sharing `(account_id, region)`. |
| `ECSTfstateStore` | `cloudjoin.ECSTfstateLookup` | Bounded read over active `terraform_state_resource` rows (`aws_ecs_service`) for `ecs_binding`. |

## Gotchas / invariants

- **Strict account + region isolation:** `RelationshipTargetStore` requires both `AccountID` and `Region` without embedded colons, and enforces exact `(account_id, region)` equality on canonical 3-part `aws:<account>:<region>` and 4-part `aws:<account>:<region>:<slice>` scope IDs while excluding `ExcludeScopeID`.
- **Fail closed on incomplete reads:** `ECSTfstateStore` fetches `limit + 1` rows and sets `Complete = false` when truncated so binding never guesses over a partial state set.
- **No direct dependency on reducer root:** this package imports only the shared `reducer/cloudjoin` contract leaf.
