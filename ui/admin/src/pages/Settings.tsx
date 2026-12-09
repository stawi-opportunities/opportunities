import { useEffect, useId, useMemo, useState, type FormEvent } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  listSettings,
  parseAdminError,
  resetSetting,
  setSetting,
  type EffectiveReport,
  type SettingView,
} from "@/api/admin-client";
import { Button, Card, ErrorBlock, LoadingSkeleton, StatusBadge, useToast } from "@/components/ui";
import { ReasonDialog } from "@/components/ReasonDialog";
import {
  confirmExplanation,
  confirmWhenHint,
  disagreement,
  GROUP_LABELS,
  groupSettings,
  initialValue,
  isDirty,
  isSafetyKnob,
  pendingRestart,
  resetExplanation,
  serverConfirmMessage,
  validateSetting,
} from "@/utils/settings";

const QK = ["admin-settings"];

export function Settings() {
  const [filter, setFilter] = useState("");
  const q = useQuery({ queryKey: QK, queryFn: listSettings });

  const groups = useMemo(() => {
    const all = q.data?.settings ?? [];
    const f = filter.trim().toLowerCase();
    const shown = f
      ? all.filter((s) => [s.key, s.label, s.description, s.env].some((t) => t.toLowerCase().includes(f)))
      : all;
    return groupSettings(shown);
  }, [q.data, filter]);

  if (q.isLoading) return <LoadingSkeleton type="card" />;
  if (q.error)
    return <ErrorBlock message="Could not load the crawl settings" detail={parseAdminError(q.error).message} onRetry={() => q.refetch()} />;

  const refresh = q.data?.refresh_interval || "30s";
  const overrides = (q.data?.settings ?? []).filter((s) => s.override !== null).length;

  return (
    <div className="mx-auto max-w-4xl">
      <header className="mb-5">
        <h1>Crawl settings</h1>
        <p className="text-sm text-secondary">
          Runtime knobs for the crawler, worker and frontier. A value set here overrides the deploy value; Reset goes back
          to it. {overrides} of {q.data?.settings.length ?? 0} overridden. Safety boundaries (the SSRF guard, the host
          blocklist) and secrets are deploy-only and not listed; sites that asked us to stop are on the Opt-outs page.
        </p>
        <label htmlFor="settings-filter" className="sr-only">
          Filter settings
        </label>
        <input
          id="settings-filter"
          type="search"
          className="input-field mt-3 sm:max-w-xs"
          placeholder="Filter by name, key or env var…"
          value={filter}
          onChange={(e) => setFilter(e.target.value)}
        />
      </header>

      {groups.length === 0 && (
        <Card>
          <p role="status" className="text-secondary">
            No setting matches “{filter}”.
          </p>
        </Card>
      )}

      <div className="grid grid-cols-[minmax(0,1fr)] gap-5">
        {groups.map(({ group, items }) => {
          const meta = GROUP_LABELS[group] ?? { title: group, blurb: "" };
          return (
            <section key={group} aria-labelledby={`group-${group}`} className="rounded-xl border border-muted bg-surface">
              <div className="border-b border-muted px-4 py-3">
                <h2 id={`group-${group}`} className="!mb-0 text-lg">
                  {meta.title}
                </h2>
                {meta.blurb && <p className="text-sm text-secondary">{meta.blurb}</p>}
              </div>
              <ul className="list-rows">
                {items.map((s) => (
                  <li key={s.key}>
                    <SettingRow setting={s} refresh={refresh} />
                  </li>
                ))}
              </ul>
            </section>
          );
        })}
      </div>
    </div>
  );
}

/** "(2 pods, since start-up)": how many pods report, and how fresh the value is. */
function inForceNotes(apply: SettingView["apply"], e: EffectiveReport): string {
  const notes = [
    (e.instances ?? 0) > 1 ? `${e.instances} pods` : "",
    apply === "restart" ? "since start-up" : "",
    e.stale ? "not reported recently" : "",
  ].filter(Boolean);
  return notes.length ? ` (${notes.join(", ")})` : "";
}

function when(iso?: string) {
  return iso ? new Date(iso).toLocaleString() : "";
}

function SettingRow({ setting: s, refresh }: { setting: SettingView; refresh: string }) {
  const qc = useQueryClient();
  const { toast } = useToast();
  const inputId = useId();
  const [value, setValue] = useState(initialValue(s));
  const [reason, setReason] = useState("");
  const [serverError, setServerError] = useState<string | null>(null);
  const [confirming, setConfirming] = useState<"save" | "reset" | null>(null);
  // The server's reason for a 428 on a setting that is not a bulk switch.
  const [serverConfirm, setServerConfirm] = useState<string | null>(null);

  // A new version (ours or someone else's) resets the field.
  useEffect(() => {
    setValue(initialValue(s));
    setServerError(null);
  }, [s.version, s.override, s.default]);

  const clientError = validateSetting(s, value);
  const dirty = isDirty(s, value);
  const pending = pendingRestart(s);
  const safety = isSafetyKnob(s);
  const whenHint = s.confirm ? null : confirmWhenHint(s);
  const effective = Object.entries(s.effective ?? {});
  const disagreements = effective.flatMap(([c, e]) => {
    const d = disagreement(c, e);
    return d ? [d] : [];
  });

  const onFail = (e: unknown, action: "save" | "reset") => {
    const err = parseAdminError(e);
    if (err.status === 409) {
      toast(`${s.label} was changed by someone else. The latest value is loaded; check it and try again.`, {
        type: "warning",
        duration: 7000,
      });
      qc.invalidateQueries({ queryKey: QK });
      return;
    }
    if (err.status === 428) {
      // The server decides when a write needs confirming (a bulk switch, or a
      // breaker loosened beyond its default): ask, then resend with confirm.
      setServerConfirm(serverConfirmMessage(err.message));
      setConfirming(action);
      return;
    }
    setServerError(err.message);
  };

  const save = useMutation({
    mutationFn: (opts: { confirm: boolean; reason: string }) =>
      setSetting(s.key, { value: value.trim(), expected_version: s.version, confirm: opts.confirm || undefined, reason: opts.reason || undefined }),
    onSuccess: () => {
      toast(`${s.label} saved`, { type: "success" });
      setReason("");
      setConfirming(null);
      setServerConfirm(null);
      qc.invalidateQueries({ queryKey: QK });
    },
    onError: (e) => {
      setConfirming(null);
      onFail(e, "save");
    },
  });

  const reset = useMutation({
    mutationFn: (opts: { confirm: boolean; reason: string }) =>
      resetSetting(s.key, { expected_version: s.version, confirm: opts.confirm, reason: opts.reason }),
    onSuccess: () => {
      toast(`${s.label} reset to the deploy value`, { type: "success" });
      setConfirming(null);
      setServerConfirm(null);
      qc.invalidateQueries({ queryKey: QK });
    },
    onError: (e) => {
      setConfirming(null);
      onFail(e, "reset");
    },
  });

  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    setServerError(null);
    if (clientError || !dirty) return;
    setServerConfirm(null);
    if (s.confirm) setConfirming("save");
    else save.mutate({ confirm: false, reason: reason.trim() });
  };

  const hint =
    s.type === "duration"
      ? `Go duration such as 90s, 15m, 48h${s.min || s.max ? ` · ${s.min ?? "…"} to ${s.max ?? "…"}` : ""}`
      : s.type === "int" || s.type === "float"
        ? s.min || s.max
          ? `${s.type === "int" ? "Whole number" : "Number"} from ${s.min ?? "…"} to ${s.max ?? "…"}`
          : undefined
        : undefined;
  const errorText = (dirty && clientError) || serverError;
  const descId = `${inputId}-desc`;
  const errId = `${inputId}-err`;

  return (
    <form onSubmit={onSubmit} noValidate className="grid gap-3 px-4 py-4 md:grid-cols-[minmax(0,1fr)_minmax(0,18rem)] md:gap-6" data-setting={s.key}>
      <div className="min-w-0">
        <div className="flex flex-wrap items-center gap-2">
          <label htmlFor={inputId} className="font-semibold">
            {s.label}
          </label>
          {s.apply === "live" ? (
            <StatusBadge variant="info" label={`Applies live (≤${refresh})`} size="sm" dot={false} />
          ) : (
            <StatusBadge variant="warning" label="Applies on next restart" size="sm" dot={false} />
          )}
          {s.confirm && <StatusBadge variant="error" label="Bulk switch" size="sm" dot={false} />}
        </div>
        <p id={descId} className="mt-1 text-sm text-secondary">
          {s.description}
        </p>
        <p className="mt-1.5 text-xs text-secondary" data-testid="effective">
          {s.override !== null ? (
            <>
              <span className="font-semibold text-main">Override: {s.override}</span>
              {s.updated_by ? ` by ${s.updated_by}` : ""}
              {s.updated_at ? ` at ${when(s.updated_at)}` : ""} · deploy default {s.default} (<code>{s.env}</code>)
            </>
          ) : (
            <>
              Uses the deploy value of <code>{s.env}</code>, or the default <span className="font-semibold text-main">{s.default}</span>
            </>
          )}
        </p>
        <p className="mt-1 text-xs text-secondary">
          <code>{s.key}</code> · read by {s.consumers.join(", ")}
        </p>
        {disagreements.length > 0 && (
          <p className="mt-1 text-xs font-semibold text-warning-ink" data-testid="disagree">
            {disagreements.join(" · ")}
          </p>
        )}
        {effective.length > 0 && (
          <p className="mt-1 text-xs text-secondary" data-testid="in-force">
            In force:{" "}
            {effective.map(([component, e], i) => (
              <span key={component}>
                {i > 0 ? " · " : ""}
                {component}{" "}
                <span className="font-semibold text-main">{e.disagree ? (e.values ?? [e.value]).join(" / ") : e.value}</span>
                {inForceNotes(s.apply, e)}
              </span>
            ))}
            {pending !== null && (
              <span className="text-warning-ink">
                {" "}
                · override <span className="font-semibold">{pending}</span> applies after restart
              </span>
            )}
          </p>
        )}
      </div>

      <div className="min-w-0">
        {s.type === "enum" || s.type === "bool" ? (
          <select
            id={inputId}
            className="input-field"
            value={value}
            aria-describedby={descId}
            onChange={(e) => {
              setValue(e.target.value);
              setServerError(null);
            }}
          >
            {(s.type === "bool" ? ["true", "false"] : (s.enum ?? [])).map((o) => (
              <option key={o} value={o}>
                {o}
                {o === s.default ? " (default)" : ""}
              </option>
            ))}
          </select>
        ) : (
          <input
            id={inputId}
            className="input-field font-mono"
            inputMode={s.type === "duration" ? "text" : s.type === "int" ? "numeric" : "decimal"}
            autoComplete="off"
            spellCheck={false}
            value={value}
            aria-invalid={errorText ? true : undefined}
            aria-describedby={`${descId}${errorText ? ` ${errId}` : ""}`}
            onChange={(e) => {
              setValue(e.target.value);
              setServerError(null);
            }}
          />
        )}
        {hint && !errorText && <p className="field-hint !text-xs">{hint}</p>}
        {whenHint && (
          <p className="field-hint !text-xs" data-testid="confirm-when">
            {whenHint}
          </p>
        )}
        {errorText && (
          <p id={errId} className="field-error" role="alert">
            {errorText}
          </p>
        )}
        {dirty && !s.confirm && (
          <>
            <label htmlFor={`${inputId}-reason`} className="sr-only">
              Reason for {s.label}
            </label>
            <input
              id={`${inputId}-reason`}
              className="input-field mt-2 !min-h-[40px] text-sm"
              placeholder="Reason (optional, audit log)"
              value={reason}
              maxLength={500}
              onChange={(e) => setReason(e.target.value)}
            />
          </>
        )}
        <div className="mt-2 flex flex-wrap gap-2">
          <Button type="submit" size="sm" disabled={!dirty || !!clientError} loading={save.isPending}>
            Save
          </Button>
          {dirty && (
            <Button type="button" size="sm" variant="ghost" onClick={() => setValue(initialValue(s))}>
              Undo
            </Button>
          )}
          <Button
            type="button"
            size="sm"
            variant="outline"
            disabled={s.override === null}
            loading={reset.isPending}
            onClick={() => setConfirming("reset")}
            title={s.override === null ? "No override to reset" : undefined}
          >
            Reset
          </Button>
        </div>
      </div>

      <ReasonDialog
        open={confirming === "save"}
        title={`Change ${s.label} to “${value.trim()}”?`}
        message={s.confirm ? confirmExplanation(s, value.trim().toLowerCase()) : (serverConfirm ?? "")}
        confirmLabel="Change it"
        busy={save.isPending}
        onConfirm={(r) => save.mutate({ confirm: true, reason: r || reason.trim() })}
        onCancel={() => {
          setConfirming(null);
          setServerConfirm(null);
        }}
      />
      <ReasonDialog
        open={confirming === "reset"}
        title={`Reset ${s.label}?`}
        message={[
          resetExplanation(s),
          s.confirm ? confirmExplanation(s, s.default) : "",
          !s.confirm && s.confirm_when ? "If that value loosens this safety rule, it applies without another check." : "",
          !safety && serverConfirm ? serverConfirm : "",
        ]
          .filter(Boolean)
          .join(" ")}
        confirmLabel="Reset"
        variant={safety || serverConfirm ? "danger" : "primary"}
        busy={reset.isPending}
        // The server always asks before resetting a safety knob (the env
        // fallback is invisible to it): this dialog is that confirmation.
        onConfirm={(r) => reset.mutate({ confirm: safety || serverConfirm !== null, reason: r })}
        onCancel={() => {
          setConfirming(null);
          setServerConfirm(null);
        }}
      />
    </form>
  );
}
