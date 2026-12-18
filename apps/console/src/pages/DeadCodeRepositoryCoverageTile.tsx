export function RepositoryCoverageTile({
  count,
  expanded,
  onToggle,
  unavailable = false,
}: {
  readonly count: number;
  readonly expanded: boolean;
  readonly onToggle: () => void;
  readonly unavailable?: boolean;
}): React.JSX.Element {
  return (
    <button
      aria-controls="dead-code-repository-breakdown"
      aria-expanded={unavailable ? false : expanded}
      aria-label={
        !unavailable && expanded ? "Hide repository breakdown" : "Show repository breakdown"
      }
      className="stat-tile dead-code-repository-tile"
      disabled={unavailable}
      onClick={onToggle}
      type="button"
    >
      <div className="stat-tile-head">
        <span>Repositories represented</span>
      </div>
      <div className="stat-tile-body">
        <strong>{unavailable ? "—" : count}</strong>
      </div>
      <div className="stat-tile-sub">
        {unavailable ? "API not available" : "current result window · select for breakdown"}
      </div>
    </button>
  );
}
