import { expect as baseExpect, test } from "@playwright/test";
import AxeBuilder from "@axe-core/playwright";
import {
  candidateState,
  signIn,
  type CandidateState,
} from "../support/session";

// Settings → Notifications: "Messages on your phone" (WhatsApp / SMS).
const expect = baseExpect.configure({ timeout: 20_000 });
test.describe.configure({ timeout: 60_000 });

const PREFS = {
  email_digest: "weekly",
  match_alerts: false,
  weekly_summary: true,
  marketing_emails: false,
};

function seeker(notifications: Record<string, unknown>): CandidateState {
  return candidateState({ notifications: { ...PREFS, ...notifications } });
}

async function openSettings(
  page: import("@playwright/test").Page,
  state: CandidateState,
) {
  await signIn(page, state, "/dashboard/#settings");
  const group = page.getByRole("group", { name: "Messages on your phone" });
  await expect(group).toBeVisible();
  return group;
}

test("a seeker who never chose sees today’s behaviour; flipping WhatsApp off saves both channels", async ({
  page,
}) => {
  const state = seeker({ whatsapp: true, sms: true, channels_chosen: false });
  const group = await openSettings(page, state);
  await expect(group.getByText(/You have not chosen yet/)).toBeVisible();
  const wa = group.getByRole("switch", { name: "WhatsApp" });
  const sms = group.getByRole("switch", { name: "SMS (text message)" });
  await expect(wa).toHaveAttribute("aria-checked", "true");
  await expect(sms).toHaveAttribute("aria-checked", "true");

  await wa.click();
  await expect(wa).toHaveAttribute("aria-checked", "false");
  await expect(group.getByText(/You have not chosen yet/)).toHaveCount(0);
  await page.getByRole("button", { name: "Save preferences" }).click();
  await expect(page.getByText("Notification preferences saved.")).toBeVisible();
  expect(state.posts["/me/notifications"]?.at(-1)).toMatchObject({
    whatsapp: false,
    sms: true,
  });

  await page.reload();
  const again = page.getByRole("group", { name: "Messages on your phone" });
  await expect(again.getByRole("switch", { name: "WhatsApp" })).toHaveAttribute(
    "aria-checked",
    "false",
  );
  await expect(
    again.getByRole("switch", { name: "SMS (text message)" }),
  ).toHaveAttribute("aria-checked", "true");
});

test("saving email settings alone does not turn the defaults into a choice", async ({
  page,
}) => {
  const state = seeker({ whatsapp: true, sms: true, channels_chosen: false });
  await openSettings(page, state);
  await page.getByRole("switch", { name: "Marketing emails" }).click();
  await page.getByRole("button", { name: "Save preferences" }).click();
  await expect(page.getByText("Notification preferences saved.")).toBeVisible();
  const sent = state.posts["/me/notifications"]?.at(-1) as Record<
    string,
    unknown
  >;
  expect(sent).toMatchObject({ marketing_emails: true });
  expect(sent).not.toHaveProperty("whatsapp");
  expect(sent).not.toHaveProperty("sms");
});

test("both phone channels off: the page says only email is left; keyboard works", async ({
  page,
}) => {
  const state = seeker({ whatsapp: true, sms: false, channels_chosen: true });
  const group = await openSettings(page, state);
  const wa = group.getByRole("switch", { name: "WhatsApp" });
  await wa.focus();
  await page.keyboard.press("Space");
  await expect(wa).toHaveAttribute("aria-checked", "false");
  await expect(group.getByRole("status")).toContainText("only by email");
  await page.keyboard.press("Enter");
  await expect(wa).toHaveAttribute("aria-checked", "true");
  await expect(group.getByRole("status")).toHaveCount(0);
});

test("every switch is a 44px target with a visible focus ring", async ({
  page,
}) => {
  await openSettings(
    page,
    seeker({ channels_chosen: true, whatsapp: true, sms: true }),
  );
  const switches = page.getByRole("switch");
  await expect(switches).toHaveCount(5);
  for (const sw of await switches.all()) {
    const box = (await sw.boundingBox())!;
    expect(box.height).toBeGreaterThanOrEqual(44);
    expect(box.width).toBeGreaterThanOrEqual(44);
  }
  await switches.first().focus();
  await page.keyboard.press("Shift+Tab");
  await page.keyboard.press("Tab");
  const shadow = await switches
    .first()
    .evaluate((el) => getComputedStyle(el).boxShadow);
  expect(shadow).not.toBe("none");
  expect(
    await page.evaluate(() => document.documentElement.scrollWidth),
  ).toBeLessThanOrEqual(page.viewportSize()!.width);
});

for (const scheme of ["light", "dark"] as const) {
  test(`${scheme} mode: the notifications panel has no serious or critical violations`, async ({
    page,
  }) => {
    await page.emulateMedia({ colorScheme: scheme });
    await openSettings(
      page,
      seeker({ channels_chosen: true, whatsapp: false, sms: false }),
    );
    await page.evaluate(() => window.scrollTo(0, 0));
    const results = await new AxeBuilder({ page })
      .include("#settings-panel")
      .withTags(["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "wcag22aa"])
      .analyze();
    const blocking = results.violations
      .filter((v) => v.impact === "serious" || v.impact === "critical")
      .flatMap((v) => v.nodes.map((n) => `${v.id}: ${n.target.join(" ")}`));
    expect(blocking).toEqual([]);
  });
}

// Review screenshots (not baselines): SEEKER_SHOTS=<dir>.
test.describe("screenshots", () => {
  test.skip(!process.env.SEEKER_SHOTS, "set SEEKER_SHOTS=<dir> to capture");
  for (const scheme of ["light", "dark"] as const) {
    test(`capture ${scheme}`, async ({ page }, info) => {
      await page.emulateMedia({ colorScheme: scheme });
      const group = await openSettings(
        page,
        seeker({ whatsapp: true, sms: true, channels_chosen: false }),
      );
      const dir = process.env.SEEKER_SHOTS!;
      const name = `${info.project.name === "mobile" ? "phone-390" : "desktop-1440"}-${scheme}`;
      await group.scrollIntoViewIfNeeded();
      await page.screenshot({
        path: `${dir}/${name}-not-chosen.png`,
        fullPage: true,
      });
      await group.getByRole("switch", { name: "WhatsApp" }).click();
      await group.getByRole("switch", { name: "SMS (text message)" }).click();
      await page.screenshot({
        path: `${dir}/${name}-email-only.png`,
        fullPage: true,
      });
    });
  }
});
