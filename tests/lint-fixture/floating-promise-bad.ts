async function fetchStatus(): Promise<string> {
  return Promise.resolve("ok");
}

export function triggerFloating(): void {
  fetchStatus();
}
