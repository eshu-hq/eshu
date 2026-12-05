// consoleErrors.ts - Collects a page's browser console errors, so a failed page
// can say why. Shared by the page runner and the a11y audit.

import type { ConsoleMessage, Page } from "playwright";

export interface ConsoleErrorLog {
  errors: readonly string[];
  stop: () => void;
}

export function collectConsoleErrors(page: Page): ConsoleErrorLog {
  const errors: string[] = [];
  const onConsole = (message: ConsoleMessage): void => {
    if (message.type() === "error" && !message.text().includes("Download the React DevTools")) {
      errors.push(message.text());
    }
  };
  page.on("console", onConsole);
  return { errors, stop: () => page.off("console", onConsole) };
}
