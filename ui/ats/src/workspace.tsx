import { createContext, useCallback, useContext, useEffect, useState, type ReactNode } from "react";
import { api, rememberedWorkspace, setCurrentWorkspace, type Workspace } from "./api";
import { errorText } from "./format";

type State =
  | { status: "loading" }
  | { status: "error"; message: string }
  | { status: "ready"; workspaces: Workspace[]; current: Workspace | null };

type Ctx = {
  state: State;
  /** Work in this workspace (one of the person's). */
  select: (id: string) => void;
  /** Reload the person's workspaces, then work in `selectId` if given. */
  reload: (selectId?: string) => Promise<void>;
};

const WorkspaceCtx = createContext<Ctx | null>(null);

/**
 * The person's workspaces (company, and a personal one for free job
 * posts) and the one they are working in. Every
 * employer call carries its id (api.ts); the server checks membership.
 */
export function WorkspaceProvider({ children }: { children: ReactNode }) {
  const [state, setState] = useState<State>({ status: "loading" });

  const pick = useCallback((workspaces: Workspace[], wanted: string) => {
    const current = workspaces.find((w) => w.id === wanted) ?? workspaces.find((w) => w.id === rememberedWorkspace()) ?? workspaces[0] ?? null;
    setCurrentWorkspace(current?.id ?? "");
    setState({ status: "ready", workspaces, current });
  }, []);

  const reload = useCallback(
    async (selectId = "") => {
      try {
        pick(await api.listMyWorkspaces(), selectId);
      } catch (e) {
        setState({ status: "error", message: errorText(e) });
      }
    },
    [pick],
  );

  // A link may name the workspace to open (?workspace=, e.g. the "new
  // applicant" message for a job post). It wins once, on load, when the
  // person is a member; otherwise the usual choice applies. The parameter
  // is then dropped so a later switch is not undone by a reload.
  useEffect(() => {
    void reload(takeWorkspaceParam());
  }, [reload]);

  const select = useCallback(
    (id: string) => {
      if (state.status === "ready") pick(state.workspaces, id);
    },
    [state, pick],
  );

  return <WorkspaceCtx.Provider value={{ state, select, reload }}>{children}</WorkspaceCtx.Provider>;
}

let linkedWorkspace: string | null = null;

/**
 * The ?workspace= the page was opened with, or "". The first call removes
 * it from the URL; later calls (Strict Mode runs effects twice) return the
 * same answer.
 */
export function takeWorkspaceParam(): string {
  if (linkedWorkspace !== null) return linkedWorkspace;
  const url = new URL(window.location.href);
  linkedWorkspace = (url.searchParams.get("workspace") ?? "").trim();
  if (url.searchParams.has("workspace")) {
    url.searchParams.delete("workspace");
    window.history.replaceState(window.history.state, "", url.pathname + url.search + url.hash);
  }
  return linkedWorkspace;
}

export function useWorkspace(): Ctx {
  const c = useContext(WorkspaceCtx);
  if (!c) throw new Error("useWorkspace outside WorkspaceProvider");
  return c;
}
