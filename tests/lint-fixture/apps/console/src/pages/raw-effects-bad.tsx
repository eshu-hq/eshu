import { useEffect } from "react";

export function RawEffectsBadPage(): string {
  useEffect(() => {
    setTimeout(() => {
      requestAnimationFrame(() => {
        requestIdleCallback(() => undefined);
      });
    }, 10);
  }, []);
  return "bad";
}
