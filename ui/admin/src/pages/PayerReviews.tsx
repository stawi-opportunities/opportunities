import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  clearPayerReview,
  listPayerReviews,
  parseAdminError,
  payerReasonLabel,
  type PayerReview,
  type PayerReviewStatus,
} from "@/api/admin-client";
import { ReasonDialog } from "@/components/ReasonDialog";
import { Button, Card, ErrorBlock, LoadingSkeleton, StatusBadge, useToast } from "@/components/ui";

const PAGE = 50;
const FILTERS: { id: PayerReviewStatus; label: string }[] = [
  { id: "review", label: "To review" },
  { id: "cleared", label: "Cleared" },
  { id: "all", label: "All" },
];

/**
 * Payer names: accounts whose payments were made under names that differ
 * from the profile, under many names, or with a payer number or name that
 * other profiles share. For account-integrity review by admins only; the
 * names are personal data and are shown nowhere else.
 */
export function PayerReviews() {
  const [status, setStatus] = useState<PayerReviewStatus>("review");
  const [page, setPage] = useState(0);
  const [clearing, setClearing] = useState<PayerReview | null>(null);
  const queryClient = useQueryClient();
  const { toast } = useToast();

  const q = useQuery({
    queryKey: ["admin-payer-reviews", status, page],
    queryFn: () => listPayerReviews(status, page, PAGE),
  });

  const clear = useMutation({
    mutationFn: ({ id, reason }: { id: string; reason: string }) => clearPayerReview(id, reason || undefined),
    onSuccess: () => {
      setClearing(null);
      toast("Review cleared.", { type: "success" });
      void queryClient.invalidateQueries({ queryKey: ["admin-payer-reviews"] });
    },
    onError: (e) => toast(`Could not clear: ${parseAdminError(e).message}`, { type: "error" }),
  });

  const items = q.data?.items ?? [];

  return (
    <div className="mx-auto max-w-5xl">
      <header className="mb-4">
        <h1>Payer names</h1>
        <p className="text-sm text-secondary">
          Accounts whose payments came from names that differ from the profile, from many names, or from a payer number
          or name other accounts share. Review them for account integrity. These names are personal data: do not copy
          them out of this page.
        </p>
      </header>

      <div role="group" aria-label="Show" className="mb-4 flex flex-wrap gap-2">
        {FILTERS.map((f) => (
          <Button
            key={f.id}
            size="sm"
            variant={status === f.id ? "primary" : "outline"}
            aria-pressed={status === f.id}
            onClick={() => {
              setStatus(f.id);
              setPage(0);
            }}
          >
            {f.label}
          </Button>
        ))}
      </div>

      {q.isLoading ? (
        <LoadingSkeleton type="table-row" rows={6} />
      ) : q.error ? (
        <ErrorBlock message="Could not load payer reviews" detail={parseAdminError(q.error).message} onRetry={() => q.refetch()} />
      ) : items.length === 0 ? (
        <Card>
          <p role="status" className="text-secondary">
            Nothing {status === "review" ? "to review" : "here"}.
          </p>
        </Card>
      ) : (
        <ol className="grid grid-cols-[minmax(0,1fr)] gap-3" aria-label="Payer reviews">
          {items.map((r) => (
            <li key={r.profile_id}>
              <ReviewCard review={r} onClear={() => setClearing(r)} />
            </li>
          ))}
        </ol>
      )}

      {(page > 0 || q.data?.has_more) && (
        <nav aria-label="Pages" className="mt-4 flex justify-center gap-2">
          <Button variant="outline" size="sm" disabled={page === 0} onClick={() => setPage((p) => Math.max(0, p - 1))}>
            Previous
          </Button>
          <Button variant="outline" size="sm" disabled={!q.data?.has_more} onClick={() => setPage((p) => p + 1)}>
            Next
          </Button>
        </nav>
      )}

      <ReasonDialog
        open={clearing !== null}
        title="Clear this review?"
        message={`Mark ${clearing?.profile_name || clearing?.handle || clearing?.profile_id || "this account"} as reviewed. It returns to the list if new payments raise a flag again.`}
        confirmLabel="Clear review"
        variant="primary"
        busy={clear.isPending}
        onConfirm={(reason) => clearing && clear.mutate({ id: clearing.profile_id, reason })}
        onCancel={() => setClearing(null)}
      />
    </div>
  );
}

function shortDate(iso?: string): string {
  if (!iso) return "—";
  const d = new Date(iso);
  return Number.isNaN(d.getTime()) ? iso : d.toISOString().slice(0, 10);
}

export function ReviewCard({ review: r, onClear }: { review: PayerReview; onClear: () => void }) {
  const open = r.status === "review";
  return (
    <article className="rounded-xl border border-muted bg-surface p-4" data-testid="payer-review">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h2 className="text-base font-semibold">
            {r.profile_name || "(no profile name)"}
            {r.handle && <span className="ml-2 font-mono text-xs text-secondary">@{r.handle}</span>}
          </h2>
          <p className="font-mono text-xs text-secondary">{r.profile_id}</p>
        </div>
        <div className="flex items-center gap-2">
          <StatusBadge
            size="sm"
            variant={open ? "warning" : r.status === "cleared" ? "success" : "neutral"}
            label={open ? "To review" : r.status === "cleared" ? "Cleared" : r.status}
          />
          {open && (
            <Button size="sm" variant="outline" onClick={onClear}>
              Clear
            </Button>
          )}
        </div>
      </div>

      {r.reasons.length > 0 && (
        <ul className="mt-3 flex flex-wrap gap-2" aria-label="Reasons">
          {r.reasons.map((reason) => (
            <li key={reason} className="tag-warn">
              {payerReasonLabel(reason)}
            </li>
          ))}
        </ul>
      )}

      {r.names.length > 0 && (
        <div className="mt-3 overflow-x-auto">
          <table className="w-full text-left text-sm">
            <caption className="sr-only">Names payments were made under</caption>
            <thead className="text-xs text-secondary">
              <tr>
                <th scope="col" className="py-1 pr-3 font-medium">
                  Payer name
                </th>
                <th scope="col" className="py-1 pr-3 font-medium">
                  Provider
                </th>
                <th scope="col" className="py-1 pr-3 font-medium">
                  Payments
                </th>
                <th scope="col" className="py-1 pr-3 font-medium">
                  First seen
                </th>
                <th scope="col" className="py-1 pr-3 font-medium">
                  Last seen
                </th>
                <th scope="col" className="py-1 font-medium">
                  Matches profile
                </th>
              </tr>
            </thead>
            <tbody>
              {r.names.map((n, i) => (
                <tr key={`${n.name}-${n.provider}-${i}`} className="border-t border-muted">
                  <td className="py-1 pr-3">{n.name}</td>
                  <td className="py-1 pr-3">{n.provider || "—"}</td>
                  <td className="py-1 pr-3">{n.count}</td>
                  <td className="py-1 pr-3">{shortDate(n.first_seen)}</td>
                  <td className="py-1 pr-3">{shortDate(n.last_seen)}</td>
                  <td className="py-1">{n.matches_profile ? "Yes" : "No"}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}

      <p className="mt-3 text-xs text-secondary">
        Payer number shared with {r.shared_contact_profiles} other account{r.shared_contact_profiles === 1 ? "" : "s"} · payer
        name shared with {r.shared_name_profiles} other account{r.shared_name_profiles === 1 ? "" : "s"} · checked{" "}
        {shortDate(r.evaluated_at)}
        {r.cleared_at && ` · cleared ${shortDate(r.cleared_at)}${r.cleared_by ? ` by ${r.cleared_by}` : ""}`}
      </p>
    </article>
  );
}
