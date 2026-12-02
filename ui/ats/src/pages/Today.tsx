import { api, type Interview } from "../api";
import { navigate } from "../router";
import { useAsync } from "../useAsync";
import { candidateName, when } from "../format";
import { EmptyState, ErrorState, PageHeader, SkeletonList, useToast } from "../components/ui";

async function downloadIcs(iv: Interview) {
  const ics = await api.getICS(iv.id);
  const url = URL.createObjectURL(new Blob([ics], { type: "text/calendar" }));
  const a = document.createElement("a");
  a.href = url;
  a.download = "interview.ics";
  a.click();
  URL.revokeObjectURL(url);
}

export function Today() {
  const { data, error, loading, reload } = useAsync(() => api.dashboard(), []);
  const toast = useToast();

  return (
    <>
      <PageHeader title="Today" intro="What needs you now, and the interviews coming up this week." />
      {error && <ErrorState message={error} onRetry={() => void reload()} />}
      {loading && !data && <SkeletonList rows={2} label="Loading today" />}
      {data && (
        <>
          <dl className="grid grid-cols-3 gap-3">
            {(
              [
                ["Open jobs", data.open_jobs],
                ["In pipeline", data.active_applications],
                ["Interviews this week", data.interviews_this_week],
              ] as const
            ).map(([label, n]) => (
              <div key={label} className="rounded-xl bg-surface-muted p-4 sm:p-5">
                <dt className="text-sm text-secondary">{label}</dt>
                <dd className="mt-1 text-3xl font-bold tabular-nums">{n}</dd>
              </div>
            ))}
          </dl>

          {data.needs_attention?.length ? (
            <section className="mt-8" aria-labelledby="next-h">
              <h2 id="next-h" className="text-xl">
                Next steps
              </h2>
              <ul className="mt-3 flex flex-col gap-2">
                {data.needs_attention.map((n) => (
                  <li key={n} className="callout-warn">
                    {n}
                  </li>
                ))}
              </ul>
            </section>
          ) : null}

          <section className="mt-8" aria-labelledby="iv-h">
            <h2 id="iv-h" className="text-xl">
              Upcoming interviews
            </h2>
            <div className="mt-3">
              {(data.upcoming_interviews || []).length === 0 ? (
                <EmptyState
                  title="No interviews booked this week"
                  action={
                    <button type="button" className="btn-primary btn-sm" onClick={() => navigate("pipeline")}>
                      Open the pipeline
                    </button>
                  }
                >
                  Choose a candidate in the pipeline and tap Schedule. They pick a time from your free hours.
                </EmptyState>
              ) : (
                <ul className="flex flex-col gap-3">
                  {data.upcoming_interviews.map((iv) => (
                    <li key={iv.id} className="card flex flex-wrap items-center justify-between gap-3 p-4 sm:p-5">
                      <div>
                        <h3 className="text-lg">{iv.job_title || "Interview"}</h3>
                        <p className="text-secondary">
                          {iv.candidate_profile_id ? `${candidateName(iv.candidate_profile_id)} · ` : ""}
                          {when(iv.slot_start)}
                        </p>
                      </div>
                      <button
                        type="button"
                        className="btn-secondary btn-sm"
                        onClick={() => void downloadIcs(iv).catch(() => toast("Could not create the calendar file.", "error"))}
                      >
                        Add to calendar
                      </button>
                    </li>
                  ))}
                </ul>
              )}
            </div>
          </section>
        </>
      )}
    </>
  );
}
