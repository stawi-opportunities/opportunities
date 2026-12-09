import { useState, type FormEvent } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  addOptOut,
  listOptOuts,
  optOutKindLabel,
  parseAdminError,
  removeOptOut,
  type OptOut,
  type OptOutKind,
} from "@/api/admin-client";
import { ReasonDialog } from "@/components/ReasonDialog";
import { Button, Card, ErrorBlock, LoadingSkeleton, ScrollTable, useToast } from "@/components/ui";

const KINDS: OptOutKind[] = ["domain", "brand", "url_prefix"];

const PLACEHOLDERS: Record<OptOutKind, string> = {
  domain: "example.co.ke",
  brand: "jobberman",
  url_prefix: "https://boards.greenhouse.io/acme",
};

/**
 * The crawl opt-out list: sites that asked us to stop crawling them. An entry
 * refuses every fetch of the site in every crawl process within 30 seconds, and
 * adding it stops the site's sources at once. robots.txt and a site's terms
 * do not keep a site out of the crawl; this list does.
 */
export function OptOuts() {
  const qc = useQueryClient();
  const { toast } = useToast();
  const [kind, setKind] = useState<OptOutKind>("domain");
  const [value, setValue] = useState("");
  const [requestedAt, setRequestedAt] = useState("");
  const [reason, setReason] = useState("");
  const [removing, setRemoving] = useState<OptOut | null>(null);

  const q = useQuery({ queryKey: ["admin-opt-outs"], queryFn: listOptOuts });

  const add = useMutation({
    mutationFn: () => addOptOut({ kind, value: value.trim(), requested_at: requestedAt || undefined }, reason.trim()),
    onSuccess: (res) => {
      const n = res.stopped_sources.length;
      toast(`Added. ${n} source${n === 1 ? "" : "s"} stopped.`, { type: "success" });
      setValue("");
      setRequestedAt("");
      setReason("");
      void qc.invalidateQueries({ queryKey: ["admin-opt-outs"] });
    },
    onError: (e) => toast(`Could not add: ${parseAdminError(e).message}`, { type: "error" }),
  });

  const remove = useMutation({
    mutationFn: ({ id, why }: { id: string; why: string }) => removeOptOut(id, why),
    onSuccess: () => {
      setRemoving(null);
      toast("Removed from the opt-out list. Its sources stay stopped until you start them.", { type: "success" });
      void qc.invalidateQueries({ queryKey: ["admin-opt-outs"] });
    },
    onError: (e) => toast(`Could not remove: ${parseAdminError(e).message}`, { type: "error" }),
  });

  const onSubmit = (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    if (!value.trim() || !reason.trim()) return;
    add.mutate();
  };

  const items = q.data?.items ?? [];

  return (
    <div className="mx-auto max-w-5xl">
      <header className="mb-4">
        <h1>Opt-outs</h1>
        <p className="text-sm text-secondary">
          Sites that asked us to stop crawling them. If a site asks us to stop, add it here: nothing is fetched from it again,
          and its sources are stopped at once. robots.txt and a site&apos;s terms do not keep a site out of the crawl; a site
          that answers with a challenge, captcha, login or ban stays blocked by itself.
        </p>
      </header>

      <Card title="Add a site">
        <form onSubmit={onSubmit} className="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <div>
            <label className="field-label" htmlFor="oo-kind">
              Match
            </label>
            <select id="oo-kind" className="input-field" value={kind} onChange={(e) => setKind(e.target.value as OptOutKind)}>
              {KINDS.map((k) => (
                <option key={k} value={k}>
                  {optOutKindLabel(k)}
                </option>
              ))}
            </select>
          </div>
          <div>
            <label className="field-label" htmlFor="oo-value">
              Site
            </label>
            <input
              id="oo-value"
              className="input-field font-mono"
              required
              value={value}
              placeholder={PLACEHOLDERS[kind]}
              onChange={(e) => setValue(e.target.value)}
            />
          </div>
          <div>
            <label className="field-label" htmlFor="oo-date">
              Asked on <span className="font-normal text-secondary">(optional, today if empty)</span>
            </label>
            <input id="oo-date" type="date" className="input-field" value={requestedAt} onChange={(e) => setRequestedAt(e.target.value)} />
          </div>
          <div>
            <label className="field-label" htmlFor="oo-reason">
              Who asked, and how
            </label>
            <input
              id="oo-reason"
              className="input-field"
              required
              value={reason}
              placeholder="Email from the site's owner, 9 Dec 2026"
              onChange={(e) => setReason(e.target.value)}
            />
          </div>
          <div className="sm:col-span-2">
            <Button type="submit" disabled={add.isPending || !value.trim() || !reason.trim()}>
              Add and stop its sources
            </Button>
          </div>
        </form>
      </Card>

      <div className="mt-4">
        {q.isLoading ? (
          <LoadingSkeleton type="table-row" rows={4} />
        ) : q.error ? (
          <ErrorBlock message="Could not load the opt-out list" detail={parseAdminError(q.error).message} onRetry={() => q.refetch()} />
        ) : items.length === 0 ? (
          <Card>
            <p role="status" className="text-secondary">
              No site has asked us to stop.
            </p>
          </Card>
        ) : (
          <Card title="Opted-out sites" padding={false}>
            <ScrollTable label="Opt-out list">
              <thead>
                <tr>
                  <th>Site</th>
                  <th>Match</th>
                  <th>Asked on</th>
                  <th>Who asked, and how</th>
                  <th>Added by</th>
                  <th></th>
                </tr>
              </thead>
              <tbody>
                {items.map((o) => (
                  <tr key={o.id}>
                    <td className="font-mono text-xs">{o.value}</td>
                    <td className="text-xs">{optOutKindLabel(o.kind)}</td>
                    <td className="text-xs">{o.requested_at.slice(0, 10)}</td>
                    <td className="text-xs">{o.reason}</td>
                    <td className="text-xs">{o.added_by}</td>
                    <td>
                      <Button size="sm" variant="outline" onClick={() => setRemoving(o)}>
                        Remove
                      </Button>
                    </td>
                  </tr>
                ))}
              </tbody>
            </ScrollTable>
          </Card>
        )}
      </div>

      <ReasonDialog
        open={removing !== null}
        title="Remove from the opt-out list?"
        message={`The crawler may fetch ${removing?.value ?? "this site"} again. Its stopped sources stay stopped until you start them. Only remove it if the site allowed it.`}
        confirmLabel="Remove"
        busy={remove.isPending}
        onConfirm={(why) => {
          if (!removing) return;
          if (!why) {
            toast("Say why the site may be crawled again (its permission, and when).", { type: "error" });
            return;
          }
          remove.mutate({ id: removing.id, why });
        }}
        onCancel={() => setRemoving(null)}
      />
    </div>
  );
}
