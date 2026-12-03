import { useState } from "react";
import { Dialog } from "./Dialog";
import { CreateWorkspaceForm } from "../pages/CreateWorkspace";
import { useWorkspace } from "../workspace";
import { isPersonal, workspaceLabel, type Workspace } from "../api";

const NEW = "__new__";

const option = (w: Workspace) => (
  <option key={w.id} value={w.id}>
    {workspaceLabel(w)}
  </option>
);

/**
 * Which workspace you are working in; switch or add a company one. The
 * kinds are grouped: company workspaces, and the personal one that holds
 * the applicants to your free job posts.
 */
export function WorkspaceSwitcher() {
  const { state, select, reload } = useWorkspace();
  const [adding, setAdding] = useState(false);
  if (state.status !== "ready" || !state.current) return null;
  const companies = state.workspaces.filter((w) => !isPersonal(w));
  const posts = state.workspaces.filter(isPersonal);
  return (
    <>
      <label htmlFor="ws-switch" className="sr-only">
        Company workspace
      </label>
      <select
        id="ws-switch"
        className="input-field max-w-[11rem] py-2 text-sm sm:max-w-[16rem]"
        value={state.current.id}
        onChange={(e) => (e.target.value === NEW ? setAdding(true) : select(e.target.value))}
      >
        {companies.length > 0 && <optgroup label="Company">{companies.map(option)}</optgroup>}
        {posts.length > 0 && <optgroup label="Job posts">{posts.map(option)}</optgroup>}
        <option value={NEW}>+ New company workspace</option>
      </select>
      <Dialog open={adding} title="New company workspace" onClose={() => setAdding(false)} sheet>
        <CreateWorkspaceForm
          onCreated={(id) => {
            setAdding(false);
            void reload(id);
          }}
        />
      </Dialog>
    </>
  );
}
