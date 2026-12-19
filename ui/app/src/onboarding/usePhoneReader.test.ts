import { act, renderHook } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';
import * as phone from './phone';
import { usePhoneReader } from './usePhoneReader';

afterEach(() => vi.useRealTimers());

it('settles when the number plans fail to load, and asks for them again', async () => {
  const plans = vi.fn<() => Promise<typeof phone>>().mockRejectedValue(new Error('offline'));
  const { result } = renderHook(() => usePhoneReader(plans));
  await act(async () => expect(await result.current.load()).toBeNull());
  expect(result.current.read).toBeNull();
  plans.mockResolvedValue(phone);
  await act(async () => expect(await result.current.load()).toBe(phone.readPhone));
  expect(result.current.read).toBe(phone.readPhone);
});

it('does not wait for ever on a slow connection, and uses the plans when they come', async () => {
  vi.useFakeTimers();
  let arrive: (m: typeof phone) => void = () => undefined;
  const plans = () => new Promise<typeof phone>((r) => (arrive = r));
  const { result } = renderHook(() => usePhoneReader(plans));
  const asked = result.current.load();
  await act(() => vi.advanceTimersByTimeAsync(8000));
  expect(await asked).toBeNull();
  await act(async () => arrive(phone));
  expect(result.current.read).toBe(phone.readPhone);
});
