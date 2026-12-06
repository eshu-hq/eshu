import { useMemo } from "react";

export function CleanMemoComponent({ label }: { readonly label: string }): string {
  return useMemo(() => label.trim(), [label]);
}
