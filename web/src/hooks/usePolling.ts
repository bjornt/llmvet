import { useEffect, useRef } from 'react';

// settle keeps a fetch's result or error for the polling run that started it:
// a run that has been replaced (its deps changed or the component went away)
// must not write over the newer one's state.
export async function settle<T>(
  run: () => Promise<T>,
  isCurrent: () => boolean,
  onData: (data: T) => void,
  onError: (err: unknown) => void,
): Promise<void> {
  try {
    const data = await run();
    if (isCurrent()) onData(data);
  } catch (err) {
    if (isCurrent()) onError(err);
  }
}

// usePolling runs load at once and then every intervalMs (0: only when deps
// change), skipping a tick while the previous load is still running. load
// receives isCurrent for settle and must not throw. The returned refresh
// runs load again outside the schedule.
export function usePolling(load: (isCurrent: () => boolean) => Promise<void>, intervalMs: number, deps: unknown[]) {
  const tickRef = useRef<() => Promise<void>>(async () => {});

  useEffect(() => {
    let current = true;
    let running = false;
    const tick = async () => {
      if (running) return;
      running = true;
      try {
        await load(() => current);
      } finally {
        running = false;
      }
    };
    tickRef.current = tick;
    void tick();
    if (intervalMs <= 0) return;
    const id = setInterval(tick, intervalMs);
    return () => {
      current = false;
      clearInterval(id);
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, deps);

  return () => void tickRef.current();
}
