import { useEffect } from "react";

export function RawEffectsAdminPage(): string {
  useEffect(() => {
    window.setTimeout(() => undefined, 50);
  }, []);
  return "admin-bad";
}
