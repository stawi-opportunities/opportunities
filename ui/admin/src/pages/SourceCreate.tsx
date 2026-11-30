import { useState, type FormEvent } from "react";
import { Link, useNavigate } from "react-router-dom";
import { useMutation } from "@tanstack/react-query";
import {
  createSource,
  dryRunNewSource,
  parseAdminError,
  SOURCE_TYPES,
  STOCK_RECIPES,
  type CreateSourceRequest,
  type DryRunNewRequest,
  type DryRunReport as Report,
} from "@/api/admin-client";
import { Button, Card, ErrorBlock, useToast } from "@/components/ui";
import { DryRunProgress, DryRunReport } from "@/components/DryRunReport";

export const PRIORITIES: Array<[number, string]> = [
  [0, "Low"],
  [1, "Normal"],
  [2, "High"],
  [3, "Urgent"],
];

type Form = {
  type: string;
  base_url: string;
  name: string;
  listing_path: string;
  country: string;
  language: string;
  kinds: string;
  crawl_interval_sec: number;
  priority: number;
  auto_approve: boolean;
  stock_recipe: string;
};

const INITIAL: Form = {
  type: "api",
  base_url: "",
  name: "",
  listing_path: "",
  country: "",
  language: "en",
  kinds: "job",
  crawl_interval_sec: 43200,
  priority: 1,
  auto_approve: false,
  stock_recipe: "",
};

const splitKinds = (s: string) => {
  const k = s
    .split(",")
    .map((x) => x.trim())
    .filter(Boolean);
  return k.length ? k : ["job"];
};

function dryRunBody(f: Form, pages: number): DryRunNewRequest {
  return {
    type: f.type,
    base_url: f.base_url.trim(),
    listing_path: f.listing_path.trim() || undefined,
    country: f.country.trim().toUpperCase() || undefined,
    language: f.language.trim() || undefined,
    kinds: splitKinds(f.kinds),
    pages,
    stock_recipe: f.stock_recipe || undefined,
  };
}

export function SourceCreate() {
  const navigate = useNavigate();
  const { toast } = useToast();
  const [form, setForm] = useState<Form>(INITIAL);
  const [pages, setPages] = useState(2);
  const [report, setReport] = useState<{ key: string; r: Report } | null>(null);
  const set = (patch: Partial<Form>) => setForm((f) => ({ ...f, ...patch }));

  const key = JSON.stringify(dryRunBody(form, pages));
  const urlOk = /^https?:\/\/\S+$/i.test(form.base_url.trim());
  const intervalOk = form.crawl_interval_sec >= 60;

  const dry = useMutation({
    mutationFn: (body: DryRunNewRequest) => dryRunNewSource(body),
    onSuccess: (r, body) => setReport({ key: JSON.stringify(body), r }),
  });

  const create = useMutation({
    mutationFn: (body: CreateSourceRequest) => createSource(body),
    onSuccess: (src) => {
      toast("Source created as pending. Verify, then approve it to start crawling.", { type: "success", duration: 6000 });
      navigate(`/sources/${encodeURIComponent(src.id)}`);
    },
  });

  const onDryRun = () => {
    if (!urlOk) return;
    dry.mutate(dryRunBody(form, pages));
  };

  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    if (!urlOk || !intervalOk) return;
    create.mutate({
      type: form.type,
      base_url: form.base_url.trim(),
      name: form.name.trim() || undefined,
      country: form.country.trim().toUpperCase() || undefined,
      language: form.language.trim() || undefined,
      listing_path: form.listing_path.trim() || undefined,
      kinds: splitKinds(form.kinds),
      crawl_interval_sec: form.crawl_interval_sec,
      priority: form.priority,
      auto_approve: form.auto_approve,
      recipe: form.stock_recipe || undefined,
    });
  };

  const stale = report && report.key !== key;

  return (
    <div className="mx-auto grid max-w-6xl gap-5 lg:grid-cols-[minmax(0,26rem)_minmax(0,1fr)] lg:items-start">
      <div>
        <Link to="/sources" className="link text-sm">
          ← Sources
        </Link>
        <h1 className="mt-1">Add source</h1>
        <p className="mb-4 text-sm text-secondary">
          Dry-run the board first: robots.txt, up to five pages, sample listings and field completeness, with nothing stored. Create
          saves it as <code>pending</code>; verify and approve it to start crawling.
        </p>

        <Card>
          <form onSubmit={onSubmit} noValidate className="grid gap-4">
            <div>
              <label className="field-label" htmlFor="base_url">
                Board URL
              </label>
              <input
                id="base_url"
                type="url"
                className="input-field"
                placeholder="https://careers.example.com"
                value={form.base_url}
                aria-invalid={form.base_url && !urlOk ? true : undefined}
                onChange={(e) => set({ base_url: e.target.value })}
              />
              {form.base_url && !urlOk && <p className="field-error">Enter a full http(s) URL.</p>}
            </div>

            <div>
              <label className="field-label" htmlFor="type">
                Crawl engine
              </label>
              <select id="type" className="input-field" value={form.type} onChange={(e) => set({ type: e.target.value })}>
                {SOURCE_TYPES.map((t) => (
                  <option key={t} value={t}>
                    {t}
                  </option>
                ))}
              </select>
              <p className="field-hint">
                <code>api</code> and <code>generic_html</code> need a recipe; <code>schema_org</code> and <code>sitemap</code> work
                without one when the site exposes structured data.
              </p>
            </div>

            <div>
              <label className="field-label" htmlFor="stock">
                Stock recipe <span className="font-normal text-secondary">(optional)</span>
              </label>
              <select id="stock" className="input-field" value={form.stock_recipe} onChange={(e) => set({ stock_recipe: e.target.value })}>
                <option value="">None (or matched by host)</option>
                {STOCK_RECIPES.map((r) => (
                  <option key={r} value={r}>
                    {r}
                  </option>
                ))}
              </select>
            </div>

            <div>
              <label className="field-label" htmlFor="listing_path">
                Listing path <span className="font-normal text-secondary">(optional)</span>
              </label>
              <input
                id="listing_path"
                className="input-field"
                placeholder="/jobs"
                value={form.listing_path}
                onChange={(e) => set({ listing_path: e.target.value })}
              />
              <p className="field-hint">The page that lists the jobs, relative to the URL. Empty when the URL is the listing.</p>
            </div>

            <div className="grid grid-cols-2 gap-3">
              <div>
                <label className="field-label" htmlFor="country">
                  Country
                </label>
                <input
                  id="country"
                  className="input-field uppercase"
                  placeholder="KE"
                  maxLength={2}
                  value={form.country}
                  onChange={(e) => set({ country: e.target.value })}
                />
              </div>
              <div>
                <label className="field-label" htmlFor="language">
                  Language
                </label>
                <input id="language" className="input-field" value={form.language} onChange={(e) => set({ language: e.target.value })} />
              </div>
              <div>
                <label className="field-label" htmlFor="interval">
                  Interval (sec)
                </label>
                <input
                  id="interval"
                  inputMode="numeric"
                  className="input-field"
                  value={form.crawl_interval_sec}
                  aria-invalid={!intervalOk || undefined}
                  onChange={(e) => set({ crawl_interval_sec: Number(e.target.value.replace(/\D/g, "")) || 0 })}
                />
                {!intervalOk && <p className="field-error">At least 60.</p>}
              </div>
              <div>
                <label className="field-label" htmlFor="priority">
                  Priority
                </label>
                <select id="priority" className="input-field" value={form.priority} onChange={(e) => set({ priority: Number(e.target.value) })}>
                  {PRIORITIES.map(([v, l]) => (
                    <option key={v} value={v}>
                      {l}
                    </option>
                  ))}
                </select>
              </div>
            </div>

            <div>
              <label className="field-label" htmlFor="kinds">
                Kinds
              </label>
              <input id="kinds" className="input-field" placeholder="job, scholarship" value={form.kinds} onChange={(e) => set({ kinds: e.target.value })} />
              <p className="field-hint">Comma-separated.</p>
            </div>

            <div>
              <label className="field-label" htmlFor="name">
                Name <span className="font-normal text-secondary">(optional)</span>
              </label>
              <input id="name" className="input-field" value={form.name} onChange={(e) => set({ name: e.target.value })} />
            </div>

            <label className="flex items-center gap-2 text-sm">
              <input type="checkbox" className="h-4 w-4" checked={form.auto_approve} onChange={(e) => set({ auto_approve: e.target.checked })} />
              Approve automatically when verification passes
            </label>

            <div className="rounded-lg bg-surface-muted p-3">
              <div className="flex flex-wrap items-end gap-2">
                <div>
                  <label className="field-label !text-xs" htmlFor="pages">
                    Pages to try
                  </label>
                  <select id="pages" className="input-field !min-h-[40px] w-24 text-sm" value={pages} onChange={(e) => setPages(Number(e.target.value))}>
                    {[1, 2, 3, 4, 5].map((n) => (
                      <option key={n} value={n}>
                        {n}
                      </option>
                    ))}
                  </select>
                </div>
                <Button type="button" variant="outline" disabled={!urlOk} loading={dry.isPending} onClick={onDryRun}>
                  Dry-run verify
                </Button>
              </div>
              {report && !stale && report.r.verdict !== "ok" && (
                <p className="field-hint">The dry run found no usable listings. You can still create it and tune its recipe.</p>
              )}
            </div>

            {create.isError && <ErrorBlock message="Create failed" detail={parseAdminError(create.error).message} />}

            <div className="flex flex-wrap gap-2">
              <Button type="submit" disabled={!urlOk || !intervalOk} loading={create.isPending}>
                Create source
              </Button>
              <Link to="/sources" className="btn-ghost btn-sm">
                Cancel
              </Link>
            </div>
          </form>
        </Card>
      </div>

      <div className="min-w-0 lg:pt-[5.5rem]">
        {dry.isPending ? (
          <DryRunProgress pages={pages} />
        ) : dry.isError ? (
          <ErrorBlock message="Dry run failed" detail={parseAdminError(dry.error).message} onRetry={onDryRun} />
        ) : report ? (
          <>
            {stale && (
              <p className="callout-warn mb-3" role="status">
                The form changed since this dry run. Run it again to check the new settings.
              </p>
            )}
            <DryRunReport report={report.r} />
          </>
        ) : (
          <div className="rounded-xl border border-dashed border-muted p-6 text-sm text-secondary">
            The dry-run report shows here: robots.txt decisions, each page fetched, field completeness, reject reasons and sample
            listings.
          </div>
        )}
      </div>
    </div>
  );
}
