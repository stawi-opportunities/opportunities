import { useState } from "react";
import { BRAND } from "@design/brand";
import { api, type Application, type Slot } from "../api";
import { useAsync } from "../useAsync";
import { errorText, stageLabel, when } from "../format";
import { EmptyState, ErrorState, PageHeader, SkeletonList, useToast } from "../components/ui";
import { SlotDialog } from "./Pipeline";

/** Candidate side: interviews employers have proposed to you. */
export function MyInterviews() {
  // Only open applications can have interviews to book: closed ones
  // (rejected, hired, withdrawn) are not asked about, one request fewer each.
  const q = useAsync(
    () => api.listMyApplications().then((r) => r.applications.filter((a) => a.status === "active")),
    [],
  );
  const [booking, setBooking] = useState<{ id: string; slots: Slot[]; name: string; applicationId: string } | null>(
    null,
  );
  const toast = useToast();
  return (
    <>
      <PageHeader
        title="My interviews"
        intro={`When an employer on ${BRAND.hireName} wants to meet you, pick a time here.`}
      />
      {q.error && <ErrorState message={q.error} onRetry={() => void q.reload()} />}
      {q.loading && !q.data && <SkeletonList rows={2} label="Loading your applications" />}
      {q.data && q.data.length === 0 && (
        <EmptyState
          title="No interview requests yet"
          action={
            <a href="/jobs/" className="btn-primary btn-sm">
              Find jobs on {BRAND.name}
            </a>
          }
        >
          Employers who move you forward will ask for a time here.
        </EmptyState>
      )}
      {q.data && q.data.length > 0 && (
        <ul className="flex flex-col gap-3">
          {q.data.map((a) => (
            <AppCard
              key={a.id}
              app={a}
              onPick={(id, slots) => setBooking({ id, slots, name: "the employer", applicationId: a.id })}
            />
          ))}
        </ul>
      )}
      <SlotDialog
        audience="candidate"
        booking={booking}
        onClose={() => setBooking(null)}
        onBooked={() => {
          setBooking(null);
          void q.reload();
          toast("You are booked. A calendar invite is on its way.");
        }}
      />
    </>
  );
}

function AppCard({ app, onPick }: { app: Application; onPick: (interviewId: string, slots: Slot[]) => void }) {
  const ivQ = useAsync(() => api.listMyInterviews(app.id).then((r) => r.interviews), [app.id]);
  const [error, setError] = useState("");
  const ivs = ivQ.data ?? [];
  const proposed = ivs.filter((iv) => iv.status === "proposed");
  const scheduled = ivs.filter((iv) => iv.status === "scheduled");
  return (
    <li className="card p-4 sm:p-5">
      <div className="flex flex-wrap items-start justify-between gap-2">
        <h2 className="text-lg">{app.job_title || "Job"}</h2>
        <span className="tag">{stageLabel(app.stage)}</span>
      </div>
      {scheduled.map((iv) => (
        <p key={iv.id} className="mt-2 font-semibold text-brand-ink">
          Interview booked: {when(iv.slot_start)}
        </p>
      ))}
      {proposed.map((iv) => (
        <button
          key={iv.id}
          type="button"
          className="btn-primary btn-sm mt-3"
          onClick={() =>
            void api
              .listMyInterviewSlots(app.id, iv.id)
              .then((r) => onPick(iv.id, r.slots || []))
              .catch((e) => setError(errorText(e)))
          }
        >
          Choose an interview time
        </button>
      ))}
      {ivQ.error && <ErrorState message={ivQ.error} onRetry={() => void ivQ.reload()} />}
      {ivQ.loading && !ivQ.data && <p className="mt-2 text-secondary">Checking for interview requests…</p>}
      {ivQ.data && proposed.length === 0 && scheduled.length === 0 && (
        <p className="mt-2 text-secondary">No interview requested yet.</p>
      )}
      {error && (
        <p role="alert" className="field-error">
          {error}
        </p>
      )}
    </li>
  );
}
