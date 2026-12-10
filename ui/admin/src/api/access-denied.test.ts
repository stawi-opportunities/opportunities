import { afterEach, describe, expect, it, vi } from "vitest";
import type { AuthRuntime } from "@stawi/auth-runtime";
import {
  guardAdminRuntime,
  isAccessDenied,
  noteAdminError,
  onAccessDenied,
  resetAccessDenied,
} from "./access-denied";

afterEach(() => resetAccessDenied());

function fakeRuntime(fail?: Error): AuthRuntime {
  const settle = () => (fail ? Promise.reject(fail) : Promise.resolve({ ok: true }));
  return { fetch: vi.fn(settle), upload: vi.fn(settle) } as unknown as AuthRuntime;
}

const forbidden = () =>
  new Error('API 403: {"error":{"code":"forbidden","message":"admin permission required"}}');

describe("admin access denied signal", () => {
  it("a 403 marks the console denied and tells every listener once", () => {
    const a = vi.fn();
    const b = vi.fn();
    onAccessDenied(a);
    onAccessDenied(b);
    noteAdminError(forbidden());
    noteAdminError(forbidden());
    expect(isAccessDenied()).toBe(true);
    expect(a).toHaveBeenCalledTimes(1);
    expect(b).toHaveBeenCalledTimes(1);
  });

  it.each([
    ["401", new Error('API 401: {"error":{"code":"unauthorized"}}')],
    ["409", new Error('API 409: {"error":{"code":"version_conflict"}}')],
    ["503", new Error('API 503: {"error":{"code":"authorization_unavailable"}}')],
    ["4031 (not a status)", new Error("API 4031: x")],
    ["network", new Error("fetch failed")],
    ["non-Error", "API 500: boom"],
  ])("%s is not access denied", (_name, err) => {
    const fn = vi.fn();
    onAccessDenied(fn);
    noteAdminError(err);
    expect(isAccessDenied()).toBe(false);
    expect(fn).not.toHaveBeenCalled();
  });

  it("an AuthError with code API_FORBIDDEN counts, whatever its message", () => {
    noteAdminError(Object.assign(new Error("forbidden"), { code: "API_FORBIDDEN" }));
    expect(isAccessDenied()).toBe(true);
  });

  it("a listener added after the 403 is told at once", () => {
    noteAdminError(forbidden());
    const fn = vi.fn();
    onAccessDenied(fn);
    expect(fn).toHaveBeenCalledTimes(1);
  });

  it("an unsubscribed listener is not told", () => {
    const fn = vi.fn();
    onAccessDenied(fn)();
    noteAdminError(forbidden());
    expect(fn).not.toHaveBeenCalled();
  });
});

describe("guardAdminRuntime", () => {
  it("reports a 403 from fetch and still rejects the caller with it", async () => {
    const err = forbidden();
    const rt = guardAdminRuntime(fakeRuntime(err));
    await expect(rt.fetch("/admin/ops/overview")).rejects.toBe(err);
    expect(isAccessDenied()).toBe(true);
  });

  it("reports a 403 from upload", async () => {
    const rt = guardAdminRuntime(fakeRuntime(forbidden()));
    await expect(rt.upload("/admin/x", new Blob() as File)).rejects.toThrow("API 403");
    expect(isAccessDenied()).toBe(true);
  });

  it("passes results and other errors through untouched", async () => {
    const ok = guardAdminRuntime(fakeRuntime());
    await expect(ok.fetch("/admin/ops/overview")).resolves.toEqual({ ok: true });
    const conflict = new Error("API 409: {}");
    const bad = guardAdminRuntime(fakeRuntime(conflict));
    await expect(bad.fetch("/admin/settings/x", { method: "PUT" })).rejects.toBe(conflict);
    expect(isAccessDenied()).toBe(false);
  });
});
