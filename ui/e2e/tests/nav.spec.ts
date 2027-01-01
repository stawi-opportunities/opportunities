import { expect, test } from "../support/test";
import { mockBackends } from "../support/mock";

const LINKS = [
  ["Jobs", "/jobs/"],
  ["Categories", "/categories/"],
  ["Pricing", "/pricing/"],
] as const;

test.describe("site header", () => {
  test("desktop: primary links in the header, current section marked", async ({
    page,
    viewport,
  }) => {
    test.skip((viewport?.width ?? 0) < 1024, "desktop only");
    await mockBackends(page);
    await page.goto("/pricing/");
    const nav = page
      .getByRole("banner")
      .getByRole("navigation", { name: "Main" });
    for (const [name, href] of LINKS) {
      await expect(
        nav.getByRole("link", { name, exact: true }),
      ).toHaveAttribute("href", href);
    }
    await expect(nav.getByRole("link", { name: "Pricing" })).toHaveAttribute(
      "aria-current",
      "page",
    );
    await expect(nav.getByRole("link", { name: "Jobs" })).not.toHaveAttribute(
      "aria-current",
      /.*/,
    );
    await expect(page.getByRole("button", { name: "Menu" })).toBeHidden();
    // Signed-out visitors do not see account links.
    await expect(nav.getByRole("link", { name: "My shortlist" })).toBeHidden();
    // Employer product options live only in Stawi Hire, never in the applicant nav.
    await expect(nav.getByRole("link", { name: "For employers", exact: true })).toHaveCount(0);
    await expect(nav.getByRole("link", { name: "Post a job", exact: true })).toHaveCount(0);
    await expect(page.locator("footer").getByRole("link", { name: "Post a job", exact: true })).toHaveCount(0);
    await expect(page.locator("footer").getByRole("link", { name: /Stawi Hire for employers/ })).toHaveCount(0);
  });

  test("the header works without JavaScript", async ({ browser }) => {
    const ctx = await browser.newContext({
      javaScriptEnabled: false,
      viewport: { width: 1440, height: 900 },
    });
    const page = await ctx.newPage();
    await page.goto("/jobs/");
    const nav = page
      .getByRole("banner")
      .getByRole("navigation", { name: "Main" });
    for (const [name, href] of LINKS) {
      await expect(
        nav.getByRole("link", { name, exact: true }),
      ).toHaveAttribute("href", href);
    }
    await expect(
      page.getByRole("banner").getByRole("link", { name: "Search jobs" }),
    ).toHaveAttribute("href", "/search/");
    await ctx.close();
  });

  test("signed-in flag shows the account links before any script runs", async ({
    page,
    viewport,
  }) => {
    test.skip((viewport?.width ?? 0) < 1024, "desktop only");
    await mockBackends(page);
    // Literally before any script runs: without the app bundle nothing can
    // check the (absent) real session and clear the hint, which is the
    // intended behaviour once the auth runtime has answered.
    await page.route("**/app/assets/**/*.js", (r) => r.abort());
    await page.addInitScript(() => localStorage.setItem("stawi.authed", "1"));
    // Only the inline head script may act: the app (which would verify the
    // session and clear the flag) does not load.
    await page.route("**/app/assets/**", (r) => r.abort());
    await page.goto("/jobs/");
    const nav = page
      .getByRole("banner")
      .getByRole("navigation", { name: "Main" });
    await expect(
      nav.getByRole("link", { name: "My shortlist" }),
    ).toHaveAttribute("href", "/dashboard/");
    await expect(nav.getByRole("link", { name: "Saved" })).toHaveAttribute(
      "href",
      "/dashboard/#saved",
    );
    // Signed-in visitors go straight to their account: the browse/pricing links
    // are hidden so subscribing takes no detour.
    for (const name of ["Jobs", "Categories", "Pricing"]) {
      await expect(nav.getByRole("link", { name, exact: true })).toBeHidden();
    }
    await expect(
      nav.getByRole("link", { name: "For employers", exact: true }),
    ).toHaveCount(0);
    await expect(
      nav.getByRole("link", { name: "Post a job", exact: true }),
    ).toHaveCount(0);
  });

  test("phone: menu opens over the page, traps focus, Escape closes and returns focus", async ({
    page,
    viewport,
  }) => {
    test.skip((viewport?.width ?? 0) >= 1024, "phone only");
    await mockBackends(page);
    await page.goto("/jobs/");
    const button = page.getByRole("button", { name: "Menu" });
    await expect(button).toHaveAttribute("aria-expanded", "false");
    const panel = page.locator("#mobile-nav");
    await expect(panel).toBeHidden();

    const before = await page.evaluate(
      () => document.querySelector("main")?.getBoundingClientRect().top,
    );
    await button.click();
    await expect(panel).toBeVisible();
    const close = page.getByRole("button", { name: "Close menu" });
    await expect(close).toHaveAttribute("aria-expanded", "true");
    for (const [name, href] of LINKS) {
      await expect(
        panel.getByRole("link", { name, exact: true }),
      ).toHaveAttribute("href", href);
    }
    // First link has focus; the page underneath did not move.
    await expect(panel.getByRole("link").first()).toBeFocused();
    const after = await page.evaluate(
      () => document.querySelector("main")?.getBoundingClientRect().top,
    );
    expect(after).toBe(before);

    // Tab cycles inside the menu (toggle + panel links), never into the page.
    for (let i = 0; i < 12; i++) {
      await page.keyboard.press("Tab");
      const inside = await page.evaluate(
        () =>
          !!document.activeElement &&
          (document
            .getElementById("mobile-nav")!
            .contains(document.activeElement) ||
            document.activeElement.hasAttribute("data-menu-toggle")),
      );
      expect(inside).toBe(true);
    }

    await page.keyboard.press("Escape");
    await expect(panel).toBeHidden();
    await expect(page.getByRole("button", { name: "Menu" })).toBeFocused();

    await page.getByRole("button", { name: "Menu" }).click();
    await panel.getByRole("link", { name: "Pricing" }).click();
    await expect(page).toHaveURL(/\/pricing\/$/);
  });

  test("theme switch in the footer flips and remembers dark mode", async ({
    page,
  }) => {
    await mockBackends(page);
    await page.goto("/pricing/");
    await page.getByRole("button", { name: "Dark mode" }).click();
    await expect(page.locator("html")).toHaveClass(/dark/);
    await page.reload();
    await expect(page.locator("html")).toHaveClass(/dark/);
    await expect(
      page.getByRole("button", { name: "Light mode" }),
    ).toBeVisible();
  });
});
