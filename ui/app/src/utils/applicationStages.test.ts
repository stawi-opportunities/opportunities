import { beforeEach, describe, expect, it, vi } from 'vitest';
import {
  LOCAL_STAGES_KEY,
  migrateLocalStages,
  stageOfApplication,
  type ApplicationStage,
} from './applicationStages';

function seed(v: unknown) {
  localStorage.setItem(LOCAL_STAGES_KEY, typeof v === 'string' ? v : JSON.stringify(v));
}
function local(): Record<string, string> | null {
  const raw = localStorage.getItem(LOCAL_STAGES_KEY);
  return raw ? JSON.parse(raw) : null;
}

describe('migrateLocalStages', () => {
  beforeEach(() => localStorage.clear());

  it('does nothing and calls no one when there is no local copy', async () => {
    const push = vi.fn();
    await migrateLocalStages(push);
    expect(push).not.toHaveBeenCalled();
    expect(local()).toBeNull();
  });

  it('pushes every local stage once, then clears the local copy', async () => {
    seed({ o1: 'interview', o2: 'hired' });
    const push = vi.fn<(id: string, s: ApplicationStage) => Promise<void>>().mockResolvedValue();
    await migrateLocalStages(push);
    expect(push.mock.calls).toEqual([
      ['o1', 'interview'],
      ['o2', 'hired'],
    ]);
    expect(local()).toBeNull();

    // A second load finds nothing left to push.
    push.mockClear();
    await migrateLocalStages(push);
    expect(push).not.toHaveBeenCalled();
  });

  it('pushes all stages at once rather than one after another', async () => {
    seed({ o1: 'interview', o2: 'offer' });
    const started: string[] = [];
    let release!: () => void;
    const gate = new Promise<void>((r) => (release = r));
    const run = migrateLocalStages(async (id) => {
      started.push(id);
      await gate;
    });
    await Promise.resolve();
    expect(started).toEqual(['o1', 'o2']);
    release();
    await run;
    expect(local()).toBeNull();
  });

  it('keeps a stage the server could not take, to retry on the next load', async () => {
    seed({ o1: 'interview', o2: 'offer' });
    const push = vi.fn(async (id: string) => {
      if (id === 'o2') throw new Error('API 503: unavailable');
    });
    await migrateLocalStages(push);
    expect(local()).toEqual({ o2: 'offer' });

    // Next load: the server is back.
    const retry = vi.fn().mockResolvedValue(undefined);
    await migrateLocalStages(retry);
    expect(retry.mock.calls).toEqual([['o2', 'offer']]);
    expect(local()).toBeNull();
  });

  it('keeps everything when offline (a network error)', async () => {
    seed({ o1: 'interview' });
    await migrateLocalStages(async () => {
      throw new TypeError('Failed to fetch');
    });
    expect(local()).toEqual({ o1: 'interview' });
  });

  it('drops a stage for an application the server does not know (404): there is nothing to attach it to', async () => {
    seed({ gone: 'interview' });
    await migrateLocalStages(async () => {
      throw new Error(
        'API 404: {"type":"about:blank","title":"application_not_found","status":404,"detail":"no application of yours for this opportunity"}'
      );
    });
    expect(local()).toBeNull();
  });

  it('keeps the stages when the server has no such endpoint yet (a bare 404)', async () => {
    seed({ o1: 'interview' });
    await migrateLocalStages(async () => {
      throw new Error('API 404: 404 page not found');
    });
    expect(local()).toEqual({ o1: 'interview' });
  });

  it('drops values that are not stages instead of sending them', async () => {
    seed({ o1: 'promoted', o2: 42, o3: 'offer' });
    const push = vi.fn().mockResolvedValue(undefined);
    await migrateLocalStages(push);
    expect(push.mock.calls).toEqual([['o3', 'offer']]);
    expect(local()).toBeNull();
  });

  it('clears a local copy that is not JSON', async () => {
    seed('{not json');
    const push = vi.fn();
    await migrateLocalStages(push);
    expect(push).not.toHaveBeenCalled();
    expect(local()).toBeNull();
  });

  it('survives storage that throws (private mode)', async () => {
    const spy = vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => {
      throw new Error('SecurityError');
    });
    const push = vi.fn();
    await expect(migrateLocalStages(push)).resolves.toBeUndefined();
    expect(push).not.toHaveBeenCalled();
    spy.mockRestore();
  });
});

describe('stageOfApplication', () => {
  it('reads the server stage, then the platform status, else applied', () => {
    expect(stageOfApplication({ stage: 'offer' })).toBe('offer');
    expect(stageOfApplication({ status: 'submitted' })).toBe('applied');
    // An older server without `stage`: the platform status still shows.
    expect(stageOfApplication({ status: 'interview' })).toBe('interview');
    expect(stageOfApplication({ status: 'screening' })).toBe('responded');
    expect(stageOfApplication({ status: 'accepted' })).toBe('hired');
    expect(stageOfApplication({ stage: 'weird' })).toBe('applied');
    expect(stageOfApplication(undefined)).toBe('applied');
  });
});
