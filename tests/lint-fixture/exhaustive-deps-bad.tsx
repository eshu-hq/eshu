import { useEffect } from "react";

export function MissingDepComponent({ label }: { readonly label: string }): string {
  useEffect(() => {
    document.title = label;
  }, []);
  return label;
}
