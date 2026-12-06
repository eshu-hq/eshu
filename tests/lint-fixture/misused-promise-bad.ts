function runVoidCallback(cb: () => void): void {
  cb();
}

export function triggerMisused(): void {
  runVoidCallback(async () => {
    await Promise.resolve();
  });
}
