import { useMemo, useState } from "react";
import { BRAND } from "@design/brand";
import { api } from "../api";
import { logout } from "../auth";
import { errorText } from "../format";
import { PageHeader, useToast } from "../components/ui";
import { EmbedJobs } from "./EmbedJobs";
import { Team } from "./Team";

/** Zones listed first: where Hire's employers are. The full IANA list follows. */
const COMMON = ["Africa/Nairobi", "Africa/Kampala", "Africa/Dar_es_Salaam", "Africa/Kigali", "Africa/Lagos", "Africa/Accra", "Africa/Johannesburg", "Africa/Cairo", "UTC"];

/** Every IANA zone the browser knows (Intl.supportedValuesOf), common ones first. */
export function timeZones(local: string = browserZone()): string[] {
  let all: string[] = [];
  try {
    all = (Intl as unknown as { supportedValuesOf?: (k: string) => string[] }).supportedValuesOf?.("timeZone") ?? [];
  } catch {
    all = [];
  }
  // The browser's own zone is always offered first, even when the list
  // above lacks it (older browsers, or an alias like "Etc/UTC").
  const first = local && !COMMON.includes(local) ? [local] : [];
  const rest = all.filter((z) => !COMMON.includes(z) && z !== local);
  return [...first, ...COMMON, ...rest];
}

function browserZone(): string {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone ?? "";
  } catch {
    return "";
  }
}

/** "America/Argentina/Buenos_Aires" -> "Buenos Aires (America/Argentina)". */
export function zoneLabel(z: string): string {
  const i = z.lastIndexOf("/");
  if (i < 0) return z;
  const city = z.slice(i + 1).replace(/_/g, " ");
  const region = z.slice(0, i);
  return region === "Africa" ? city : `${city} (${region.replace(/_/g, " ")})`;
}

export function Settings({ onSignedOut }: { onSignedOut: () => void }) {
  const zones = useMemo(timeZones, []);
  const [tz, setTz] = useState(() => {
    const local = Intl.DateTimeFormat().resolvedOptions().timeZone;
    return local && zones.includes(local) ? local : "Africa/Nairobi";
  });
  const [busy, setBusy] = useState(false);
  const toast = useToast();

  const saveHours = async () => {
    setBusy(true);
    try {
      const rules = [1, 2, 3, 4, 5].flatMap((weekday) => [
        { weekday, start: "09:00", end: "12:00" },
        { weekday, start: "14:00", end: "17:00" },
      ]);
      await api.setAvailability({ timezone: tz, rules });
      toast("Interview hours saved: weekdays 9 to 12 and 2 to 5.");
    } catch (e) {
      toast(errorText(e), "error");
    } finally {
      setBusy(false);
    }
  };

  return (
    <>
      <PageHeader title="Settings" />
      <section className="panel" aria-labelledby="hours-h">
        <h2 id="hours-h" className="text-xl">
          Interview hours
        </h2>
        <p className="mt-1 text-secondary">Candidates can only book inside these hours.</p>
        <div className="mt-4 max-w-sm">
          <label htmlFor="tz" className="field-label">
            Your time zone
          </label>
          <select id="tz" className="input-field" value={tz} onChange={(e) => setTz(e.target.value)}>
            {zones.map((z) => (
              <option key={z} value={z}>
                {zoneLabel(z)}
              </option>
            ))}
          </select>
        </div>
        <button type="button" className="btn-primary mt-5" onClick={() => void saveHours()} disabled={busy} aria-busy={busy || undefined}>
          {busy ? "Saving…" : "Use weekdays, 9 to 12 and 2 to 5"}
        </button>
      </section>

      <EmbedJobs />

      <Team />

      <section className="panel mt-6" aria-labelledby="acct-h">
        <h2 id="acct-h" className="text-xl">
          Account
        </h2>
        <p className="mt-1 text-secondary">You use the same account on {BRAND.name} and {BRAND.hireName}.</p>
        <div className="mt-4 flex flex-wrap gap-3">
          <button
            type="button"
            className="btn-secondary"
            onClick={() =>
              void logout()
                .catch(() => undefined)
                .finally(onSignedOut)
            }
          >
            Sign out
          </button>
          <a href="/" className="btn-ghost">
            Back to {BRAND.name}
          </a>
        </div>
      </section>
    </>
  );
}
