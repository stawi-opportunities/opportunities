import type { Page, Route } from "@playwright/test";
import { expect, test } from "../support/test";
import { API } from "../support/mock";
import { candidateState, signIn } from "../support/session";
// eslint-disable-next-line @typescript-eslint/ban-ts-comment
// @ts-ignore -- plain ESM fixture module shared with the fixture API server
import { JOBS } from "../fixtures/data.mjs";

// Job side-chat keeps one conversation across listings, but a listing the
// seeker only looks at must leave nothing behind: only a job they write about
// while it is open enters the history, as a compact reference.

type ChatBody = {
  message: string;
  history?: { role: string; content: string; job?: Record<string, string> }[];
  opportunity?: {
    id?: string;
    slug?: string;
    title?: string;
    description?: string;
  };
};

// A phrase from the fixture listing body (DESCRIPTION_HTML).
const BODY_PHRASE = "Identifying key technical and project risks";

const cors = {
  "access-control-allow-origin": "*",
  "access-control-allow-headers": "*",
  "access-control-allow-methods": "GET, POST, PUT, DELETE, OPTIONS",
};

/** Records chat turns; registered after signIn so it wins for /me/chat. */
async function routeChat(page: Page): Promise<ChatBody[]> {
  const turns: ChatBody[] = [];
  await page.route(`${API}/matching/me/chat`, async (r: Route) => {
    if (r.request().method() === "OPTIONS")
      return r.fulfill({ status: 204, headers: cors });
    const body = r.request().postDataJSON() as ChatBody;
    turns.push(body);
    return r.fulfill({
      status: 200,
      headers: cors,
      json: {
        reply: `About ${body.opportunity?.title}: you look like a good fit.`,
        fields: {},
        missing: [],
        ready: false,
      },
    });
  });
  return turns;
}

async function openChat(page: Page, path: string) {
  await page.goto(path);
  await page
    .locator("#mount-job-detail[data-island-ready]")
    .waitFor({ state: "attached" });
  // The assistant opens in the job page's "Ask about this job" sheet.
  await page
    .getByRole("button", { name: "Ask about this job" })
    .filter({ visible: true })
    .first()
    .click();
  const chat = page.getByRole("dialog", { name: "Ask about this job" });
  await expect(
    chat.getByRole("log", { name: "Opportunity assistant" }),
  ).toBeVisible();
  return chat;
}

test("only the job the seeker writes about enters the chat history", async ({
  page,
}) => {
  const [job1, job2, job3] = JOBS.slice(0, 3) as {
    slug: string;
    title: string;
    company: string;
  }[];
  // Sign in (the app's real OIDC flow against the stub issuer), landing on job 1.
  await signIn(page, candidateState(), `/jobs/${job1.slug}/`);
  const turns = await routeChat(page);

  // View job 1 and job 2; write about job 2 while it is open.
  let chat = await openChat(page, `/jobs/${job1.slug}/`);
  await expect(chat.getByTestId("job-context-bar")).toContainText(job1.title);
  chat = await openChat(page, `/jobs/${job2.slug}/`);
  await expect(chat.getByTestId("job-context-bar")).toContainText(job2.title);
  await chat.getByRole("button", { name: "Am I a fit?" }).click();
  await expect(
    chat.getByText(`About ${job2.title}: you look like a good fit.`),
  ).toBeVisible();
  await expect(chat.getByTestId("chat-job-ref")).toContainText(
    `About ${job2.title}`,
  );

  // A second message on job 2 carries the compact reference in its history.
  await chat
    .getByLabel("Ask a question about this opportunity")
    .fill("And the salary?");
  await chat.getByRole("button", { name: "Send", exact: true }).click();
  await expect(
    chat.getByText(`About ${job2.title}: you look like a good fit.`),
  ).toHaveCount(2);

  // View job 3 without writing.
  chat = await openChat(page, `/jobs/${job3.slug}/`);
  await expect(chat.getByTestId("job-context-bar")).toContainText(job3.title);

  // Two turns reached the server, both about job 2.
  expect(turns).toHaveLength(2);
  expect(turns.map((t) => t.opportunity?.slug)).toEqual([job2.slug, job2.slug]);
  expect(turns[0]?.history ?? []).toEqual([]);
  // The listing travels as this turn's context...
  expect(turns[0]?.opportunity?.description).toContain(BODY_PHRASE);
  // ...while the history carries only the compact reference.
  const history = turns[1]?.history ?? [];
  expect(history[0]?.job).toEqual({
    id: expect.any(String),
    slug: job2.slug,
    title: job2.title,
    company: job2.company,
  });
  expect(JSON.stringify(history)).not.toContain(BODY_PHRASE);
  expect(JSON.stringify(history)).not.toContain(job1.title);

  // The stored history holds job 2 once, compactly, and nothing of jobs 1 and 3.
  const stored = await page.evaluate(() =>
    sessionStorage.getItem("stawi.opportunity.chat.v2"),
  );
  const parsed = JSON.parse(stored ?? "{}") as {
    jobs: { id: string; title: string; company?: string }[];
    messages: { role: string; content: string; job?: { title: string } }[];
  };
  expect(parsed.jobs).toHaveLength(1);
  expect(parsed.jobs[0]).toMatchObject({ slug: job2.slug, title: job2.title });
  expect(parsed.messages.filter((m) => m.job).map((m) => m.job?.title)).toEqual(
    [job2.title, job2.title],
  );
  expect(stored).not.toContain(job1.title);
  expect(stored).not.toContain(job3.title);
  expect(stored).not.toContain("description");
  expect(stored).not.toContain(BODY_PHRASE);

  // The transcript on job 3 still shows only the job 2 exchange.
  await expect(chat.getByTestId("chat-job-ref")).toHaveCount(1);
  await expect(chat.getByText(/You're viewing/)).toHaveCount(0);
});
