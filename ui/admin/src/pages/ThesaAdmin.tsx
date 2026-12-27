import { useState, type FormEvent } from "react";
import { useSearchParams } from "react-router-dom";
import { Card } from "@/components/ui";

// The shared admin for every partition. StawiCV-specific tooling stays in
// this app; anything that applies to all partitions (tenancy, settings,
// audit, notifications, payments, analytics) is done in Thesa.
const THESA_ORIGIN = "https://thesa.stawi.org";

// Shortcuts to the sections operators reach most. The path goes through the
// iframe so the operator stays in one window.
const shortcuts = [
  { label: "Thesa home", path: "/" },
  { label: "Tenancy", path: "/services/tenancy" },
  { label: "Settings", path: "/services/setting" },
  { label: "Notifications", path: "/services/notification" },
  { label: "Payments", path: "/services/payment" },
  { label: "Audit log", path: "/services/audit" },
];

function normalisePath(raw: string): string {
  const p = raw.trim();
  if (!p) return "/";
  return p.startsWith("/") ? p : `/${p}`;
}

export function ThesaAdmin() {
  const [params, setParams] = useSearchParams();
  const path = normalisePath(params.get("path") ?? "/");
  const [draft, setDraft] = useState(path);
  const src = `${THESA_ORIGIN}${path}`;

  const go = (next: string) => {
    const p = normalisePath(next);
    setDraft(p);
    setParams(p === "/" ? {} : { path: p });
  };

  const submit = (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    go(draft);
  };

  return (
    <div>
      <div style={{ marginBottom: "1rem" }}>
        <h1 style={{ margin: 0 }}>Thesa admin</h1>
        <p
          style={{
            margin: "0.25rem 0 0",
            color: "var(--c-text-secondary)",
            fontSize: "0.88rem",
          }}
        >
          Shared administration for every partition. StawiCV-specific tools
          stay in this admin.
        </p>
      </div>

      <Card>
        <form
          onSubmit={submit}
          style={{ display: "flex", gap: "0.5rem", flexWrap: "wrap", marginBottom: "0.75rem" }}
        >
          <input
            value={draft}
            onChange={(e) => setDraft(e.target.value)}
            aria-label="Thesa path"
            placeholder="/services/tenancy"
            style={{
              flex: 1,
              minWidth: "16rem",
              padding: "0.35rem 0.5rem",
              fontSize: "0.85rem",
              border: "1px solid var(--c-border)",
              borderRadius: "var(--radius-sm)",
            }}
          />
          <button type="submit">Open path</button>
          <a
            href={src}
            target="_blank"
            rel="noopener noreferrer"
            style={{ alignSelf: "center", fontSize: "0.85rem" }}
          >
            Open in a new tab
          </a>
        </form>
        <div style={{ display: "flex", gap: "0.4rem", flexWrap: "wrap", marginBottom: "0.75rem" }}>
          {shortcuts.map((s) => (
            <button
              key={s.path}
              type="button"
              onClick={() => go(s.path)}
              style={{
                padding: "0.25rem 0.6rem",
                borderRadius: "var(--radius-md)",
                border: "1px solid var(--c-border)",
                background: path === s.path ? "rgb(var(--sw-brand-soft))" : "transparent",
                fontWeight: path === s.path ? 600 : 400,
                fontSize: "0.82rem",
                cursor: "pointer",
              }}
            >
              {s.label}
            </button>
          ))}
        </div>
        <iframe
          title="Thesa admin"
          src={src}
          style={{
            width: "100%",
            height: "calc(100vh - 16rem)",
            minHeight: "28rem",
            border: "1px solid var(--c-border)",
            borderRadius: "var(--radius-md)",
            background: "var(--c-surface)",
          }}
        />
      </Card>
    </div>
  );
}
