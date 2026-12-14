// Pagination-block allowlist for the pre-auth GET /api/v0/auth/providers body.
// The handler (go/internal/query/auth_providers_handler.go) always emits the
// canonical pagination.Metadata block (go/internal/query/pagination), and this
// validator pins it to that exact key set so a new field cannot ride along on a
// public, unauthenticated response unnoticed.

// paginationRequiredKeys are the always-present fields of the canonical
// pagination.Metadata block (go/internal/query/pagination/pagination.go); the
// providers handler adds next_args only while another page exists and never
// sets suggested_rollup_tool, so neither suggested_rollup_tool nor any other
// key is allowed.
const paginationRequiredKeys = [
  "mode",
  "returned",
  "limit",
  "total_count",
  "total_count_accuracy",
  "total_pages",
  "current_page",
  "has_more",
] as const;
const paginationNumberKeys = [
  "returned",
  "limit",
  "total_count",
  "total_pages",
  "current_page",
] as const;
const paginationAllowedKeys: readonly string[] = [...paginationRequiredKeys, "next_args"];
const totalCountAccuracies: readonly string[] = ["exact", "lower_bound", "estimate"];
function unexpectedKeys(
  name: string,
  value: Record<string, unknown>,
  allowed: readonly string[],
): string[] {
  return Object.keys(value)
    .filter((key) => !allowed.includes(key))
    .map((key) => `${name}: unexpected field "${key}"`);
}

// validatePaginationBlock returns the problems found in the "pagination" value
// of a GET /api/v0/auth/providers body (empty means it matches the allowlist).
export function validatePaginationBlock(name: string, value: unknown): string[] {
  if (value === null || typeof value !== "object" || Array.isArray(value)) {
    return [`${name}: "pagination" is not an object`];
  }
  const block = value as Record<string, unknown>;
  const problems = unexpectedKeys(`${name} pagination`, block, paginationAllowedKeys);
  for (const key of paginationRequiredKeys) {
    if (!(key in block)) {
      problems.push(`${name} pagination: "${key}" is missing`);
    }
  }
  if (block.mode !== "offset") {
    problems.push(`${name} pagination: "mode" is not "offset"`);
  }
  if (
    typeof block.total_count_accuracy !== "string" ||
    !totalCountAccuracies.includes(block.total_count_accuracy)
  ) {
    problems.push(
      `${name} pagination: "total_count_accuracy" is outside exact|lower_bound|estimate`,
    );
  }
  for (const key of paginationNumberKeys) {
    if (typeof block[key] !== "number") {
      problems.push(`${name} pagination: "${key}" is not a number`);
    }
  }
  if (typeof block.has_more !== "boolean") {
    problems.push(`${name} pagination: "has_more" is not a boolean`);
  }
  if ("next_args" in block) {
    const nextArgs = block.next_args;
    if (nextArgs === null || typeof nextArgs !== "object" || Array.isArray(nextArgs)) {
      problems.push(`${name} pagination: "next_args" is not an object`);
    } else {
      const record = nextArgs as Record<string, unknown>;
      problems.push(...unexpectedKeys(`${name} pagination next_args`, record, ["offset"]));
      if (typeof record.offset !== "number") {
        problems.push(`${name} pagination next_args: "offset" is not a number`);
      }
    }
  }
  return problems;
}
