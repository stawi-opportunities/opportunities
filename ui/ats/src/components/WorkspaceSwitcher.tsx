import { useState } from "react";
import { Dialog } from "./Dialog";
import { CreateWorkspaceForm } from "../pages/CreateWorkspace";
import { useWorkspace } from "../workspace";

const NEW = "__new__";

/** Which company workspace you are working in; switch or add one. */
export function WorkspaceSwitcher() {
  const { state, select, reload } = useWorkspace();
  const [adding, setAdding] = useState(false);
  if (state.status !== "ready" || !state.current) return null;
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
        {state.workspaces.map((w) => (
          <option key={w.id} value={w.id}>
            {w.name}
          </option>
        ))}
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
