// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen, within } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { ToastProvider } from "@/components/ui";
import { AccessContext, type AdminAccess } from "./access";
import { Layout } from "./Layout";

vi.mock("@/api/admin-client", () => ({
  authRuntime: () => ({
    getClaims: () => Promise.resolve({ email: "someone@example.com" }),
    logout: () => Promise.resolve(),
  }),
}));

afterEach(cleanup);

function renderAs(access: AdminAccess, path = "/") {
  render(
    <AccessContext.Provider value={access}>
      <ToastProvider>
        <MemoryRouter initialEntries={[path]}>
          <Routes>
            <Route path="/*" element={<Layout />} />
          </Routes>
        </MemoryRouter>
      </ToastProvider>
    </AccessContext.Provider>,
  );
  const nav = screen.getByRole("navigation", { name: "Admin sections" });
  return within(nav)
    .getAllByRole("link")
    .map((a) => [a.textContent, a.getAttribute("href")]);
}

describe("Layout nav", () => {
  it("shows a moderator only Posts to review", () => {
    expect(renderAs("moderator", "/jobs?review=posts")).toEqual([
      ["Posts to review", "/jobs?review=posts"],
    ]);
  });

  it("shows an admin every section plus Users & settings", () => {
    const links = renderAs("admin");
    const labels = links.map(([l]) => l);
    expect(labels).toContain("Sources");
    expect(labels).toContain("Jobs");
    expect(labels).toContain("Crawl settings");
    expect(labels).not.toContain("Definitions");
    expect(links).toContainEqual(["Users & settings", "/users"]);
    expect(labels).not.toContain("Posts to review");
  });

  it("hides the quick-jump forms from a moderator", () => {
    renderAs("moderator", "/jobs?review=posts");
    expect(screen.queryByLabelText("Opportunity slug")).toBeNull();
  });
});
