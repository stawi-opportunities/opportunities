import { useEffect, useRef } from "react";
import { authRuntime } from "@/api/admin-client";
import { getConfig } from "@/utils/config";

/**
 * Users & settings: the platform admin console (@stawi/admin) for the Stawi
 * CV partition — who has access and with which roles (moderators included),
 * and the service setup wizards. It shares this app's signed-in runtime and
 * talks to the platform services through the api gateway root.
 */
export function UsersSettings() {
  const target = useRef<HTMLDivElement>(null);

  useEffect(() => {
    const el = target.current;
    if (!el) return;
    let handle: { unmount(): void } | undefined;
    let left = false;
    // Loaded on demand: only owners and admins open this page.
    void import("@stawi/admin").then(({ mount }) => {
      if (left) return;
      handle = mount({
        runtime: authRuntime(),
        target: el,
        apiBaseUrl: getConfig().candidatesAPIURL.trim().replace(/\/+$/, ""),
      });
    });
    return () => {
      left = true;
      handle?.unmount();
    };
  }, []);

  return (
    <section aria-labelledby="users-settings-title">
      <h1 id="users-settings-title">
        Users &amp; settings
      </h1>
      <div ref={target} data-testid="stawi-admin" />
    </section>
  );
}
