import { useCallback, useEffect, useRef, useState } from 'react';

type ReadPhone = typeof import('./phone').readPhone;

/** How long a press of Finish waits for the number plans. */
const WAIT_MS = 8000;

const importPlans = () => import('./phone');

/**
 * The phone reader, loaded behind the first questions: most of its size is
 * the number plans. `read` is null until it is here. `load` asks for it again
 * after a failure, and settles with null when it cannot be had in time.
 */
export function usePhoneReader(plans = importPlans): {
  read: ReadPhone | null;
  load: () => Promise<ReadPhone | null>;
} {
  const [read, setRead] = useState<ReadPhone | null>(null);
  const live = useRef(true);
  const load = useCallback(async () => {
    let timer: ReturnType<typeof setTimeout> | undefined;
    try {
      const late = new Promise<never>((_, reject) => {
        timer = setTimeout(() => reject(new Error('timeout')), WAIT_MS);
      });
      const loading = plans().then((m) => {
        if (live.current) setRead(() => m.readPhone);
        return m.readPhone;
      });
      return await Promise.race([loading, late]);
    } catch {
      return null;
    } finally {
      clearTimeout(timer);
    }
  }, [plans]);
  useEffect(() => {
    live.current = true;
    void load();
    return () => {
      live.current = false;
    };
  }, [load]);
  return { read, load };
}
