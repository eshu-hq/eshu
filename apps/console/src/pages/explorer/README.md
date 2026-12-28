# Graph Explorer workbench (`/explorer`)

`/explorer` has three tabs. The page and its tabs use no `useEffect` and no
`eslint-disable`. Each tab reads through `useAsyncResource` with an
`AbortSignal` and `resetDataOnReload`, so a newer read cancels the older one and
a failed read clears its rows instead of leaving them under the error. Only the
active tab mounts, so inactive tabs send no requests.

| Tab | Requests | What it shows |
| --- | --- | --- |
| Graph Explorer (default) | `POST /entities/resolve` (limit 1), then `POST /code/relationships` (Direct) or the service context, deployment trace, or entity map (Neighborhood) | The graph canvas, layer filters, and inspector. |
| Entity Matches | `POST /entities/resolve` with `limit` and `offset` | Every indexed entity the name resolves to, one Go page at a time. |
| Context & Relations | `GET /entities/{entity_id}/context` | One entity's relationships and Go's truncation facts. |

## URL state

`tab`, `q` (the search), `entity_id` (the Context tab's entity), `offset`, and
`limit` live in the query string, and the default tab is left out. A tab switch
keeps `q` and `entity_id` and clears `offset` and `limit`. Outside a router the
same state lives in component state, and links fall back to plain anchors
(`components/RouterSafeLink.tsx`).

## Paging and truncation

- Entity Matches follows the server-side `POST /entities/resolve` paging
  contract. The API clamps `limit` to 1..100 and refuses an `offset` outside
  0..199. Next appears only when the API sends `next_offset`. The total is
  labeled exact or lower bound from `pagination.total_count_accuracy`. When
  `truncated` is true and `next_offset` is null, the page says more matches sit
  past the 200-row resolve window.
- Context & Relations follows the server-side `GET /entities/{entity_id}/context`
  limits contract. The route takes no paging parameters and cuts relationships
  at 50 rows, so the tab pages 10, 25, or 50 rows over what the API returned.
  When `result_limits.relationship_count` is larger than the rows returned, the
  tab shows it as the pre-cut total (server cap). It calls that total exact only
  when `relationships_complete` is not `false`. When `relationships_complete` is
  `false`, an upstream read hit its own limit, so the tab labels the count a
  lower bound ("at least N"), in the server-cap line too. A 404 shows as a
  not-found state, not an error.
- A past-the-end Entity Matches offset (no rows, offset above 0) keeps the
  pager, so Previous steps back to rows that exist.
- Graph Explorer and Entity Matches tag typed input and user graph requests
  with the `?q=` they were issued under. A link or Back/Forward that moves
  `?q=` takes effect even after a search or a center.
- Retry re-reads the same offset and entity.

## Fixtures

Demo mode (`src/api/demoRouterSupport.ts`) and the Playwright doubles
(`e2e/mockApiEntityWorkbench.ts`) serve the same synthetic fixtures from
`src/api/demoEntityWorkbenchFixtures.ts`.
