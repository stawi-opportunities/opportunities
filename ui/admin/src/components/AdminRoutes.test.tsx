// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen } from "@testing-library/react";
import { MemoryRouter, useLocation } from "react-router-dom";
import { AccessContext, type AdminAccess } from "./access";
import { AdminRoutes } from "./AdminRoutes";

vi.mock("./Layout", async () => {
  const { Outlet } = await import("react-router-dom");
  return { Layout: () => <Outlet /> };
});
vi.mock("@/pages/JobsList", () => ({ JobsList: () => <p>jobs page</p> }));
vi.mock("@/pages/UsersSettings", () => ({ UsersSettings: () => <p>users page</p> }));
vi.mock("@/pages/OpsOverview", () => ({ OpsOverview: () => <p>ops page</p> }));
vi.mock("@/pages/SourceList", () => ({ SourceList: () => <p>sources page</p> }));
vi.mock("@/pages/ManagedWorkbench", () => ({ ManagedWorkbench: () => <p>managed page</p> }));

function Where() {
  const l = useLocation();
  return <output data-testid="where">{l.pathname + l.search}</output>;
}

afterEach(cleanup);

function at(access: AdminAccess, path: string) {
  render(
    <AccessContext.Provider value={access}>
      <MemoryRouter initialEntries={[path]}>
        <AdminRoutes />
        <Where />
      </MemoryRouter>
    </AccessContext.Provider>,
  );
  return screen.getByTestId("where").textContent;
}

describe("AdminRoutes", () => {
  it.each(["/", "/sources", "/settings", "/users", "/jobs", "/jobs?hidden=false"])(
    "keeps a moderator on Posts to review (%s)",
    (path) => {
      expect(at("moderator", path)).toBe("/jobs?review=posts");
      expect(screen.getByText("jobs page")).toBeTruthy();
    },
  );

  it("lets an admin reach every page", () => {
    expect(at("admin", "/sources")).toBe("/sources");
    expect(screen.getByText("sources page")).toBeTruthy();
    cleanup();
    expect(at("admin", "/users")).toBe("/users");
    expect(screen.getByText("users page")).toBeTruthy();
    cleanup();
    expect(at("admin", "/jobs?hidden=false")).toBe("/jobs?hidden=false");
    cleanup();
    expect(at("admin", "/managed")).toBe("/managed");
    expect(screen.getByText("managed page")).toBeTruthy();
  });
});
