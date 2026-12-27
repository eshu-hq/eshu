// Negative: export const FakeCommentComponent = () => <div />;
/* Negative: export function FakeBlockComponent() { return <span />; } */

export interface BadgeProps {
  label: string;
}

const rawSnippet = "export function FakeStringComponent() { return <p />; }";
const sampleProps: BadgeProps = { label: "ok" };

export function PriceBadge(
  props: BadgeProps,
) {
  function formatLabel(raw: string): string {
    return raw.trim();
  }
  return <section data-label={formatLabel(props.label)}>{props.label}</section>;
}

export const StatusCard = ({ label }: BadgeProps) => (
  <article>
    <span>{label}</span>
  </article>
);
