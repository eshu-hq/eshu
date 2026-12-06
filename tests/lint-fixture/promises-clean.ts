async function fetchStatus(): Promise<string> {
  return Promise.resolve("ok");
}

function runVoidCallback(cb: () => void): void {
  cb();
}

export function triggerClean(): void {
  void fetchStatus();
  runVoidCallback(() => {
    void fetchStatus();
  });
}
