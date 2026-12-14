import { useState } from "react";
import { BRAND } from "@design/brand";
import { embedAccent, embedFrameSnippet, embedScriptSnippet } from "../embed";
import { useToast } from "../components/ui";
import { useWorkspace } from "../workspace";

/** Settings panel: the copyable snippet for this workspace's open roles. */
export function EmbedJobs() {
  const { state } = useWorkspace();
  const toast = useToast();
  const [accent, setAccent] = useState(BRAND.themeColor);
  if (state.status !== "ready" || !state.current) return null;

  const companyID = state.current.partition_id;
  const color = embedAccent(accent);
  const script = companyID ? embedScriptSnippet(companyID, color) : "";
  const frame = companyID ? embedFrameSnippet(companyID, color) : "";

  const copy = (text: string) => {
    void navigator.clipboard.writeText(text).then(
      () => toast("Snippet copied."),
      () => toast("Select the snippet and copy it.", "error"),
    );
  };

  return (
    <section className="panel mt-6" aria-labelledby="embed-h">
      <h2 id="embed-h" className="text-xl">
        Embed jobs
      </h2>
      <p className="mt-1 text-secondary">
        Paste this on your website to list the open roles published from this workspace. Each role links to its page on {BRAND.name}.
      </p>
      {companyID ? (
        <>
          <p className="mt-4 text-sm text-secondary">
            Company id <span className="font-semibold text-main">{companyID}</span>. It stays the same if you rename the company.
          </p>
          <div className="mt-4 max-w-xs">
            <label htmlFor="embed-accent" className="field-label">
              Accent colour
            </label>
            <input
              id="embed-accent"
              className="input-field h-11 w-full"
              type="color"
              value={color}
              onChange={(e) => setAccent(e.target.value)}
            />
          </div>

          <h3 className="mt-6 text-lg" id="embed-script-h">
            Script
          </h3>
          <pre className="mt-3 max-w-full overflow-x-auto whitespace-pre-wrap break-all rounded-xl bg-surface-muted p-4 text-sm" aria-labelledby="embed-script-h">
            <code>{script}</code>
          </pre>
          <button type="button" className="btn-secondary mt-3" onClick={() => copy(script)}>
            Copy script
          </button>

          <h3 className="mt-6 text-lg" id="embed-frame-h">
            iframe
          </h3>
          <p className="mt-1 text-secondary">The same list, when the page should not run a script. Links open the job in the top window.</p>
          <pre className="mt-3 max-w-full overflow-x-auto whitespace-pre-wrap break-all rounded-xl bg-surface-muted p-4 text-sm" aria-labelledby="embed-frame-h">
            <code>{frame}</code>
          </pre>
          <button type="button" className="btn-secondary mt-3" onClick={() => copy(frame)}>
            Copy iframe
          </button>
        </>
      ) : (
        <p className="mt-4 text-secondary">This workspace is still being set up. The snippet will appear here once it is ready.</p>
      )}
    </section>
  );
}
