import { expect as baseExpect, test } from "@playwright/test";
import {
  candidateState,
  signIn,
  type CandidateState,
} from "../support/session";

// Settings → Notifications: instant match alerts. GET /me/notifications
// reports the setting in effect (on for a subscriber until they turn it
// off); the page shows it and saves the seeker's change.
const expect = baseExpect.configure({ timeout: 20_000 });
test.describe.configure({ timeout: 60_000 });

function seeker(matchAlerts: boolean): CandidateState {
  return candidateState({
    notifications: {
      email_digest: "weekly",
      match_alerts: matchAlerts,
      weekly_summary: true,
      marketing_emails: false,
      whatsapp: true,
      sms: true,
      channels_chosen: false,
    },
  });
}

async function alertsSwitch(
  page: import("@playwright/test").Page,
  state: CandidateState,
) {
  await signIn(page, state, "/dashboard/#settings");
  const sw = page.getByRole("switch", { name: "Instant match alerts" });
  await expect(sw).toBeVisible();
  await expect(
    page.getByRole("button", { name: "Save preferences" }),
  ).toBeEnabled();
  return sw;
}

test("a subscriber sees instant match alerts on, and the page says they are on for subscribers", async ({
  page,
}) => {
  const sw = await alertsSwitch(page, seeker(true));
  await expect(sw).toHaveAttribute("aria-checked", "true");
  await expect(
    page.getByText(/On for subscribers: your best 2 new matches/),
  ).toBeVisible();
});

test("a subscriber who turns alerts off saves it, and it stays off", async ({
  page,
}) => {
  const state = seeker(true);
  const sw = await alertsSwitch(page, state);
  await sw.click();
  await expect(sw).toHaveAttribute("aria-checked", "false");
  await page.getByRole("button", { name: "Save preferences" }).click();
  await expect(page.getByText("Notification preferences saved.")).toBeVisible();
  expect(state.posts["/me/notifications"]?.at(-1)).toMatchObject({
    match_alerts: false,
  });

  await page.reload();
  const again = page.getByRole("switch", { name: "Instant match alerts" });
  await expect(
    page.getByRole("button", { name: "Save preferences" }),
  ).toBeEnabled();
  await expect(again).toHaveAttribute("aria-checked", "false");
});

test("a free seeker sees instant match alerts off", async ({ page }) => {
  const sw = await alertsSwitch(page, seeker(false));
  await expect(sw).toHaveAttribute("aria-checked", "false");
});

test("saving other settings does not send the alerts setting", async ({
  page,
}) => {
  const state = seeker(true);
  await alertsSwitch(page, state);
  await page.getByRole("switch", { name: "Marketing emails" }).click();
  await page.getByRole("button", { name: "Save preferences" }).click();
  await expect(page.getByText("Notification preferences saved.")).toBeVisible();
  const sent = state.posts["/me/notifications"]?.at(-1) as Record<
    string,
    unknown
  >;
  expect(sent).toMatchObject({ marketing_emails: true });
  expect(sent).not.toHaveProperty("match_alerts");
});
