// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, waitFor } from "@testing-library/react";

const runtime = { id: "host-runtime" };
const unmount = vi.fn();
type Handle = { version: string; unmount: () => void; getAuthState: () => string };
const mount = vi.fn<(opts: Record<string, unknown>) => Handle>(() => ({
  version: "1.6.0",
  unmount,
  getAuthState: () => "authenticated",
}));

vi.mock("@stawi/admin", () => ({ mount: (opts: Record<string, unknown>) => mount(opts) }));
vi.mock("@/api/admin-client", () => ({ authRuntime: () => runtime }));
vi.mock("@/utils/config", () => ({
  getConfig: () => ({ candidatesAPIURL: "https://api.example.test/" }),
}));

import { UsersSettings } from "./UsersSettings";

afterEach(() => {
  cleanup();
  mount.mockClear();
  unmount.mockClear();
});

describe("UsersSettings", () => {
  it("does not mount when the page is left before the console loads", async () => {
    const { unmount: leave } = render(<UsersSettings />);
    leave();
    await new Promise((r) => setTimeout(r, 0));
    expect(mount).not.toHaveBeenCalled();
  });

  it("mounts @stawi/admin with the host's auth runtime and the gateway base", async () => {
    const { getByTestId } = render(<UsersSettings />);
    await waitFor(() => expect(mount).toHaveBeenCalledTimes(1));
    const opts = mount.mock.calls[0]![0];
    expect(opts.runtime).toBe(runtime);
    expect(opts.target).toBe(getByTestId("stawi-admin"));
    expect(opts.apiBaseUrl).toBe("https://api.example.test");
  });

  it("unmounts the console when the page goes away", async () => {
    const { unmount: leave } = render(<UsersSettings />);
    await waitFor(() => expect(mount).toHaveBeenCalledTimes(1));
    leave();
    expect(unmount).toHaveBeenCalledTimes(1);
  });
});
