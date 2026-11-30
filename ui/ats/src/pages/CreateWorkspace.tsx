import { useState, type FormEvent } from "react";
import { BRAND } from "@design/brand";
import { api, toRpcError } from "../api";
import { errorText } from "../format";
import { HireHeader } from "../components/Shell";
import { useWorkspace } from "../workspace";

/** The form: company name in, workspace out. Used on first run and in the switcher. */
export function CreateWorkspaceForm({ onCreated, autoFocus = true }: { onCreated: (id: string) => void; autoFocus?: boolean }) {
  const [name, setName] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (name.trim().length < 2) {
      setError("Enter your company name (at least 2 characters).");
      return;
    }
    setBusy(true);
    setError("");
    try {
      const { workspace } = await api.createWorkspace(name.trim());
      onCreated(workspace.id);
    } catch (err) {
      // The server asks for a verified email before a workspace is made.
      setError(
        toRpcError(err).code === "permission_denied"
          ? "Verify your email address in your Stawi CV account first, then try again."
          : errorText(err),
      );
      setBusy(false);
    }
  };
  return (
    <form onSubmit={(e) => void submit(e)} noValidate>
      <label htmlFor="ws-name" className="field-label">
        Company name
      </label>
      <input
        id="ws-name"
        className="input-field"
        value={name}
        maxLength={100}
        autoComplete="organization"
        data-autofocus={autoFocus || undefined}
        onChange={(e) => setName(e.target.value)}
        aria-invalid={error ? true : undefined}
        aria-describedby={error ? "ws-name-err" : "ws-name-help"}
      />
      <p id="ws-name-help" className="field-hint">
        Candidates see this name on your jobs.
      </p>
      {error && (
        <p id="ws-name-err" role="alert" className="field-error">
          {error}
        </p>
      )}
      <button type="submit" className="btn-primary mt-5 w-full sm:w-auto" disabled={busy} aria-busy={busy || undefined}>
        {busy ? "Creating…" : "Create workspace"}
      </button>
    </form>
  );
}

/** First run: the person has no workspace yet. */
export function CreateWorkspace() {
  const { reload } = useWorkspace();
  return (
    <div className="min-h-dvh">
      <HireHeader />
      <main id="main-content" className="container-page max-w-xl pb-16 pt-8 sm:pt-14">
        <h1 className="text-3xl">Create your company workspace</h1>
        <p className="mt-3 text-secondary">
          Your jobs, candidates and interviews live in your company workspace. Only people you invite can see it.
          You can join other companies on {BRAND.hireName} later.
        </p>
        <section className="panel mt-6">
          <CreateWorkspaceForm onCreated={(id) => void reload(id)} />
        </section>
      </main>
    </div>
  );
}
