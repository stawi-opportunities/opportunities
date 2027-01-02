import { readFile } from "node:fs/promises";
import { expect as baseExpect, test, type Page } from "@playwright/test";
import { candidateState, signIn } from "../support/session";

// Settings, Privacy & data: download my data and delete my account, on a phone.
// The matching API (DELETE /matching/me, POST /matching/me/export-data) is
// mocked in support/session.ts.
const expect = baseExpect.configure({ timeout: 20_000 });
test.describe.configure({ timeout: 60_000 });
test.use({ viewport: { width: 390, height: 844 } });

async function openAccount(page: Page) {
  await page.getByRole("tab", { name: "Privacy & data" }).click();
  await expect(
    page.getByRole("button", { name: "Download my data" }),
  ).toBeVisible();
}

async function expectTapTarget(page: Page, name: string) {
  const box = await page.getByRole("button", { name }).boundingBox();
  expect(box?.height ?? 0).toBeGreaterThanOrEqual(44);
}

test("download my data saves a JSON file of the seeker data", async ({
  page,
}) => {
  const state = await signIn(
    page,
    candidateState(),
    "/dashboard/#settings",
    "/dashboard/",
  );
  await openAccount(page);
  await expectTapTarget(page, "Download my data");

  const download = page.waitForEvent("download");
  await page.getByRole("button", { name: "Download my data" }).click();
  const file = await download;

  expect(file.suggestedFilename()).toBe("stawi-cv-my-data-2026-12-09.json");
  const saved = JSON.parse(
    await readFile((await file.path())!, "utf8"),
  ) as Record<string, unknown>;
  expect(saved.profile).toMatchObject({ name: "Amina W" });
  expect(saved.saved_jobs).toEqual([
    { opportunity_id: "opp-1", title: "Night nurse" },
  ]);
  await expect(
    page.getByRole("status").filter({ hasText: "Your file is downloading" }),
  ).toContainText("stawi-cv-my-data-2026-12-09.json");
  expect(state.posts["/me/export-data"]).toHaveLength(1);
  expect(
    await page.evaluate(() => document.documentElement.scrollWidth),
  ).toBeLessThanOrEqual(390);
});

test("delete is refused while the plan still renews, with a way to the plan", async ({
  page,
}) => {
  const state = candidateState({
    subscription: "active",
    plan: "starter",
    deleteError: {
      status: 409,
      body: {
        type: "about:blank",
        title: "plan_renews",
        status: 409,
        detail:
          "Your plan still renews every month. Cancel it in Settings, Subscription first, then delete your account.",
      },
    },
  });
  await signIn(page, state, "/dashboard/#settings", "/dashboard/");
  await openAccount(page);

  await page.getByRole("button", { name: "Delete my account" }).click();
  await page.getByRole("button", { name: "Yes, delete everything" }).click();

  const alert = page.getByRole("alert");
  await expect(alert).toContainText("still renews every month");
  await alert.getByRole("link", { name: "Go to your plan" }).click();
  await expect(
    page.getByRole("tab", { name: /plan|subscription/i, selected: true }),
  ).toBeVisible();
  expect(state.deleted).toBeFalsy();
});

test("delete my account: confirm, delete, sign out and land on the home page", async ({
  page,
}) => {
  const state = await signIn(
    page,
    candidateState(),
    "/dashboard/#settings",
    "/dashboard/",
  );
  await openAccount(page);

  await page.getByRole("button", { name: "Delete my account" }).click();
  const confirm = page.getByRole("region", { name: "Delete your account?" });
  await expect(confirm).toContainText("saved jobs");
  await expect(confirm).toContainText("Your sign-in account");
  await expect(confirm).toContainText("cannot be undone");
  await expectTapTarget(page, "Yes, delete everything");
  await expectTapTarget(page, "Keep my account");

  // Changing your mind keeps everything.
  await page.getByRole("button", { name: "Keep my account" }).click();
  await expect(confirm).toBeHidden();
  expect(state.posts["/me"]).toBeUndefined();

  await page.getByRole("button", { name: "Delete my account" }).click();
  await page.getByRole("button", { name: "Yes, delete everything" }).click();

  await page.waitForURL((u) => u.pathname === "/", { timeout: 20_000 });
  expect(state.deleted).toBe(true);
  expect(state.posts["/me"]).toHaveLength(1);
});
