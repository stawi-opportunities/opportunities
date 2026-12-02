import { useCallback, useEffect, useState } from "react";
import { Link, useNavigate, useParams, useSearchParams } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  activateRecipe,
  dryRunSource,
  generateRecipe,
  getSourcesHealth,
  parseAdminError,
  rejectSourceWithReason,
  rollbackRecipeTo,
  setCrawlLimits,
  softDeleteSource,
  sourceLifecycle,
  validateRecipe,
  getActiveRecipe,
  getSource,
  getSourceTrace,
  listCrawlRuns,
  listRecipeHistory,
  resetCrawlRun,
  testRecipe,
  testSourceExtract,
  updateSource,
  type CrawlRunRow,
  type DryRunReport as DryRunReportData,
  type RecipeTestReport,
  type SourceTraceResponse,
  type UpdateSourceRequest,
} from "@/api/admin-client";
import { Button, Card, ErrorBlock, LoadingSkeleton, StatusBadge, useToast, ScrollTable } from "@/components/ui";
import { ReasonDialog } from "@/components/ReasonDialog";
import { DryRunProgress, DryRunReport } from "@/components/DryRunReport";
import { HealthCell } from "@/components/SourceHealth";
import { PRIORITIES } from "@/pages/SourceCreate";
import { countrySummary, discoveryLabel } from "@/components/DiscoveryReviewQueue";

const fieldStyle: React.CSSProperties = {
  width: "100%",
  padding: "0.4rem 0.55rem",
  border: "1px solid var(--c-border)",
  borderRadius: "var(--radius-sm)",
  fontSize: "0.85rem",
  boxSizing: "border-box",
};

type Tab = "overview" | "settings" | "recipe" | "dryrun" | "runs";
const TABS: Tab[] = ["overview", "settings", "recipe", "dryrun", "runs"];

type Danger = "stop" | "delete" | "reject" | { rollback: number } | null;

export function SourceTrace() {
  const { id } = useParams<{ id: string }>();
  const navigate = useNavigate();
  const { toast } = useToast();
  const qc = useQueryClient();
  const [params, setParams] = useSearchParams();
  const tabParam = params.get("tab") as Tab | null;
  const tab: Tab = tabParam && TABS.includes(tabParam) ? tabParam : "overview";
  const setTab = (t: Tab) => setParams(t === "overview" ? {} : { tab: t }, { replace: true });
  const [danger, setDanger] = useState<Danger>(null);
  const [dryPages, setDryPages] = useState(2);
  const [dryReport, setDryReport] = useState<DryRunReportData | null>(null);
  const [dryError, setDryError] = useState<string | null>(null);
  const [busy, setBusy] = useState<string | null>(null);
  const [recipeJSON, setRecipeJSON] = useState("");
  const [testReport, setTestReport] = useState<RecipeTestReport | null>(null);

  const source = useQuery({
    queryKey: ["source", id],
    queryFn: () => getSource(id!),
    enabled: !!id,
  });

  const trace = useQuery({
    queryKey: ["source-trace", id],
    queryFn: () => getSourceTrace(id!, "24h"),
    enabled: !!id,
    refetchInterval: 30_000,
  });

  const runs = useQuery({
    queryKey: ["crawl-runs", id],
    queryFn: () => listCrawlRuns(id!, 20),
    enabled: !!id,
  });

  const recipe = useQuery({
    queryKey: ["recipe", id],
    queryFn: () => getActiveRecipe(id!),
    enabled: !!id,
  });

  const health = useQuery({
    queryKey: ["sources-health", [id]],
    queryFn: () => getSourcesHealth([id!]),
    enabled: !!id,
  });

  const history = useQuery({
    queryKey: ["recipe-history", id],
    queryFn: () => listRecipeHistory(id!),
    enabled: !!id && tab === "recipe",
  });

  useEffect(() => {
    if (recipe.data?.recipe) {
      setRecipeJSON(JSON.stringify(recipe.data.recipe, null, 2));
    } else if (recipe.data && !recipe.data.has_recipe) {
      setRecipeJSON("");
    }
  }, [recipe.data]);

  const invalidate = useCallback(() => {
    qc.invalidateQueries({ queryKey: ["source", id] });
    qc.invalidateQueries({ queryKey: ["source-trace", id] });
    qc.invalidateQueries({ queryKey: ["crawl-runs", id] });
    qc.invalidateQueries({ queryKey: ["recipe", id] });
    qc.invalidateQueries({ queryKey: ["recipe-history", id] });
    qc.invalidateQueries({ queryKey: ["sources"] });
  }, [qc, id]);

  const act = async (label: string, fn: () => Promise<unknown>) => {
    if (!id) return;
    setBusy(label);
    try {
      await fn();
      toast(`${label} ok`, { type: "success" });
      invalidate();
    } catch (e: unknown) {
      toast(`${label} failed: ${parseAdminError(e).message}`, { type: "error" });
    } finally {
      setBusy(null);
      setDanger(null);
    }
  };

  const parseRecipe = (): unknown => {
    try {
      return JSON.parse(recipeJSON);
    } catch (e) {
      throw new Error(`Recipe JSON is invalid: ${e instanceof Error ? e.message : String(e)}`);
    }
  };

  const runDry = async (withEditorRecipe: boolean) => {
    if (!id) return;
    setTab("dryrun");
    setDryError(null);
    setDryReport(null);
    setBusy("Dry run");
    try {
      const body = withEditorRecipe ? { pages: dryPages, recipe: parseRecipe() } : { pages: dryPages };
      setDryReport(await dryRunSource(id, body));
    } catch (e) {
      setDryError(parseAdminError(e).message);
    } finally {
      setBusy(null);
    }
  };

  const saveSettings = useMutation({
    mutationFn: (v: { body: UpdateSourceRequest; reason: string }) => updateSource(id!, v.body, v.reason),
    onSuccess: () => {
      toast("Settings saved", { type: "success" });
      invalidate();
    },
    onError: (e: Error) => toast(e.message, { type: "error" }),
  });

  if (!id) return <ErrorBlock message="Missing source id" />;
  if (source.isLoading) return <LoadingSkeleton type="card" />;
  if (source.error)
    return (
      <ErrorBlock message="Failed to load source" detail={String(source.error)} />
    );
  if (!source.data) return null;

  const s = source.data;
  const sourceHealth = health.data?.health[id];
  const summary = (trace.data as SourceTraceResponse | undefined)?.summary;
  const recent = (trace.data as SourceTraceResponse | undefined)?.recent_crawls ?? [];
  const runRows: CrawlRunRow[] = runs.data?.runs ?? [];
  const activeRun = runRows.find(
    (r) => r.status === "running" || r.status === "paused",
  );

  return (
    <div>
      <header style={{ marginBottom: "1rem" }}>
        <Link to="/sources" style={{ fontSize: "0.85rem" }}>
          ← Sources
        </Link>
        <h1 style={{ margin: "0.35rem 0 0.25rem" }}>
          {s.name || s.id}{" "}
          <small style={{ color: "var(--c-text-secondary)", fontWeight: "normal" }}>
            ({s.type})
          </small>
        </h1>
        <p style={{ margin: "0 0 0.5rem" }}>
          <strong>{s.base_url}</strong>
          {s.listing_path ? (
            <span style={{ color: "var(--c-text-secondary)" }}> + {s.listing_path}</span>
          ) : null}{" "}
          · {s.country || "—"} ·{" "}
          <StatusBadge
            variant={
              s.status === "active"
                ? "success"
                : s.status === "paused" || s.status === "pending"
                  ? "warning"
                  : "neutral"
            }
            label={s.status}
            size="sm"
          />{" "}
          · health {(s.health_score ?? 0).toFixed(2)}
          {s.needs_tuning ? (
            <>
              {" "}
              <StatusBadge variant="warning" label="needs tuning" size="sm" />
            </>
          ) : null}
          {recipe.data?.has_recipe ? (
            <>
              {" "}
              <StatusBadge variant="success" label="has recipe" size="sm" />
            </>
          ) : (
            <>
              {" "}
              <StatusBadge variant="neutral" label="no recipe" size="sm" />
            </>
          )}
        </p>

        <div style={{ display: "flex", flexWrap: "wrap", gap: "0.4rem" }}>
          <Button
            disabled={!!busy}
            onClick={() => act("Crawl", () => sourceLifecycle(id, "crawl"))}
          >
            {busy === "Crawl" ? "…" : "Crawl now"}
          </Button>
          <Button
            variant="outline"
            disabled={!!busy}
            onClick={() =>
              act("Test extract", async () => {
                const r = await testSourceExtract(id);
                setTestReport(r);
                setTab("recipe");
              })
            }
          >
            Test extract
          </Button>
          <Button variant="outline" disabled={!!busy} loading={busy === "Dry run"} onClick={() => runDry(false)}>
            Dry run
          </Button>
          <Button
            variant="outline"
            disabled={!!busy}
            onClick={() => act("Verify", () => sourceLifecycle(id, "verify"))}
          >
            Verify
          </Button>
          {(s.status === "verified" ||
            (s.status === "paused" && s.discovery_review === "pending")) && (
            <Button
              disabled={!!busy}
              onClick={() => act("Approve", () => sourceLifecycle(id, "approve"))}
            >
              Approve
            </Button>
          )}
          {(s.status === "pending" ||
            s.status === "verified" ||
            s.status === "verifying" ||
            s.discovery_review === "pending") && (
            <Button
              variant="outline"
              disabled={!!busy}
              onClick={() => setDanger("reject")}
            >
              Reject
            </Button>
          )}
          {s.status === "active" || s.status === "degraded" ? (
            <Button
              variant="outline"
              disabled={!!busy}
              onClick={() => act("Pause", () => sourceLifecycle(id, "pause"))}
            >
              Pause
            </Button>
          ) : null}
          {s.status === "paused" ? (
            <Button
              variant="outline"
              disabled={!!busy}
              onClick={() => act("Resume", () => sourceLifecycle(id, "resume"))}
            >
              Resume
            </Button>
          ) : null}
          {s.status !== "disabled" ? (
            <Button
              variant="outline"
              disabled={!!busy}
              onClick={() => setDanger("stop")}
            >
              Stop
            </Button>
          ) : (
            <Button
              variant="outline"
              disabled={!!busy}
              onClick={() => act("Start", () => sourceLifecycle(id, "start"))}
            >
              Start
            </Button>
          )}
          <Button
            variant="danger"
            disabled={!!busy}
            onClick={() => setDanger("delete")}
          >
            Delete
          </Button>
          <Link to={`/seeds/${encodeURIComponent(id)}/digest`} className="btn-secondary btn-sm">
            Day digest
          </Link>
          <Link to={`/audit?resource_id=${encodeURIComponent(id)}`} className="btn-ghost btn-sm">
            Audit
          </Link>
        </div>
        {s.status === "paused" && s.discovery_review === "pending" && (
          <p className="callout mt-3 max-w-2xl" role="status">
            Found by automatic discovery ({discoveryLabel(s)}) and paused for review.{" "}
            <strong>Dry run</strong> it, then <strong>Approve</strong> to start crawling or <strong>Reject</strong> to keep it out.
          </p>
        )}
        {(s.status === "pending" || s.status === "verified") && (
          <p className="callout mt-3 max-w-2xl" role="status">
            {s.status === "pending" ? (
              <>
                Next: <strong>Dry run</strong> to see what it would produce, then <strong>Verify</strong>. A source that passes
                verification becomes <code>verified</code>{s.auto_approve ? " and is approved automatically." : "; approve it to start crawling."}
              </>
            ) : (
              <>
                Verified. <strong>Approve</strong> to make it active and schedule its first crawl.
              </>
            )}
          </p>
        )}
      </header>

      <ReasonDialog
        open={danger === "stop"}
        title="Stop this source?"
        message="It is disabled: no crawls are scheduled until it is started again. Its listings stay until reconcile or expiry removes them."
        confirmLabel="Stop"
        busy={busy === "Stop"}
        onConfirm={(r) => act("Stop", () => sourceLifecycle(id, "stop", r))}
        onCancel={() => setDanger(null)}
      />
      <ReasonDialog
        open={danger === "delete"}
        title="Delete this source?"
        message="A soft delete: the source disappears from the list and is never crawled. The row is kept, so the change can be undone from the database."
        confirmLabel="Delete"
        busy={busy === "Delete"}
        onConfirm={(r) =>
          act("Delete", async () => {
            await softDeleteSource(id, r);
            navigate("/sources");
          })
        }
        onCancel={() => setDanger(null)}
      />
      <ReasonDialog
        open={danger === "reject"}
        title="Reject this source?"
        message="It is marked rejected and never crawled. The reason is stored on the source and in the audit log."
        confirmLabel="Reject"
        busy={busy === "Reject"}
        onConfirm={(r) => act("Reject", () => rejectSourceWithReason(id, r))}
        onCancel={() => setDanger(null)}
      />
      <ReasonDialog
        open={typeof danger === "object" && danger !== null}
        title={`Roll back to recipe v${typeof danger === "object" && danger ? danger.rollback : ""}?`}
        message="That version becomes the active recipe; the next crawl uses it. The current one stays in the history."
        confirmLabel="Roll back"
        busy={!!busy?.startsWith("Rollback")}
        onConfirm={(r) => {
          if (typeof danger === "object" && danger) {
            const v = danger.rollback;
            act(`Rollback v${v}`, () => rollbackRecipeTo(id, v, r));
          }
        }}
        onCancel={() => setDanger(null)}
      />

      <div
        style={{
          display: "flex",
          gap: "0.4rem",
          marginBottom: "1rem",
          flexWrap: "wrap",
        }}
      >
        {(
          [
            ["overview", "Overview"],
            ["settings", "Settings"],
            ["recipe", "Recipe & test"],
            ["dryrun", "Dry-run report"],
            ["runs", "Crawl runs"],
          ] as const
        ).map(([k, label]) => (
          <Button
            key={k}
            size="sm"
            variant={tab === k ? "primary" : "outline"}
            onClick={() => setTab(k)}
          >
            {label}
          </Button>
        ))}
      </div>

      {tab === "overview" && (
        <div
          className="grid grid-cols-1 gap-4 lg:grid-cols-[minmax(0,1fr)_minmax(0,1.2fr)]"
        >
          <Card>
            <h2 style={{ marginTop: 0, fontSize: "1rem" }}>Last run and 7 days</h2>
            <div className="mb-4">
              {health.isLoading ? (
                <LoadingSkeleton rows={2} />
              ) : sourceHealth ? (
                <HealthCell h={sourceHealth} listingsAvailable={!!health.data?.listings_available} />
              ) : (
                <p className="text-sm text-secondary">No crawl runs yet.</p>
              )}
            </div>
            <h2 style={{ marginTop: 0, fontSize: "1rem" }}>24h summary</h2>
            {trace.isLoading && <p>Loading…</p>}
            {summary && (
              <ScrollTable>
                <tbody>
                  <tr>
                    <td>Crawl jobs</td>
                    <td>
                      {summary.crawl_jobs} ({summary.crawl_jobs_failed} failed)
                    </td>
                  </tr>
                  <tr>
                    <td>Emitted</td>
                    <td>{summary.variants_emitted}</td>
                  </tr>
                  <tr>
                    <td>Published</td>
                    <td>{summary.variants_published}</td>
                  </tr>
                  <tr>
                    <td>Rejected</td>
                    <td>{summary.variants_rejected}</td>
                  </tr>
                </tbody>
              </ScrollTable>
            )}
            {summary &&
              Object.keys(summary.rejection_reasons ?? {}).length > 0 && (
                <>
                  <h3 style={{ fontSize: "0.9rem" }}>Rejection reasons</h3>
                  <ul>
                    {Object.entries(summary.rejection_reasons).map(
                      ([reason, count]) => (
                        <li key={reason}>
                          <code>{reason}</code> × {count}
                        </li>
                      ),
                    )}
                  </ul>
                </>
              )}
            {s.discovery_evidence && (
              <>
                <h3 style={{ fontSize: "0.9rem" }}>Discovery</h3>
                <p className="text-xs text-secondary" style={{ margin: "0 0 0.25rem" }}>
                  {discoveryLabel(s)} · {s.discovery_evidence.african_jobs} of {s.discovery_evidence.sampled_jobs} sampled jobs in
                  Africa ({countrySummary(s.discovery_evidence, 8)}) · robots {s.discovery_evidence.robots_allowed ? "allow" : "block"} ·
                  terms {(s.discovery_evidence.terms_verdict || "unchecked").replace("_", " ")}
                  {s.discovery_review ? ` · review ${s.discovery_review}` : ""}
                </p>
                <pre
                  style={{
                    fontSize: "0.75rem",
                    overflow: "auto",
                    maxHeight: 200,
                    background: "var(--c-bg)",
                    padding: "0.5rem",
                    borderRadius: 4,
                  }}
                >
                  {JSON.stringify(s.discovery_evidence, null, 2)}
                </pre>
              </>
            )}
            {s.verification_report && (
              <>
                <h3 style={{ fontSize: "0.9rem" }}>Last verification</h3>
                <pre
                  style={{
                    fontSize: "0.75rem",
                    overflow: "auto",
                    maxHeight: 200,
                    background: "var(--c-bg)",
                    padding: "0.5rem",
                    borderRadius: 4,
                  }}
                >
                  {JSON.stringify(s.verification_report, null, 2)}
                </pre>
              </>
            )}
          </Card>
          <Card padding={false}>
            <div style={{ padding: "0.75rem 1rem 0" }}>
              <h2 style={{ margin: 0, fontSize: "1rem" }}>Recent crawls</h2>
            </div>
            {recent.length === 0 ? (
              <p
                style={{
                  color: "var(--c-text-secondary)",
                  padding: "0.75rem 1rem",
                }}
              >
                No crawls in the window.
              </p>
            ) : (
              <ScrollTable>
                <thead>
                  <tr>
                    <th>Scheduled</th>
                    <th>Status</th>
                    <th>Found</th>
                    <th>Stored</th>
                    <th>ms</th>
                  </tr>
                </thead>
                <tbody>
                  {recent.map((c) => (
                    <tr key={c.crawl_job_id}>
                      <td style={{ whiteSpace: "nowrap" }}>
                        {new Date(c.scheduled_at).toLocaleString()}
                      </td>
                      <td>
                        <code>{c.status}</code>
                      </td>
                      <td>{c.jobs_found}</td>
                      <td>{c.jobs_stored}</td>
                      <td>{c.duration_ms}</td>
                    </tr>
                  ))}
                </tbody>
              </ScrollTable>
            )}
          </Card>
        </div>
      )}

      {tab === "settings" && (
        <div className="grid max-w-3xl grid-cols-[minmax(0,1fr)] gap-4">
          <Card>
            <h2 style={{ marginTop: 0, fontSize: "1rem" }}>Edit source</h2>
            <SettingsForm
              key={s.id}
              source={s}
              busy={saveSettings.isPending}
              onSave={(body, reason) => saveSettings.mutate({ body, reason })}
            />
          </Card>
          <CrawlLimitsCard
            sourceId={id}
            recipe={recipe.data?.recipe ?? null}
            hasRecipe={!!recipe.data?.has_recipe}
            onSaved={invalidate}
          />
        </div>
      )}

      {tab === "dryrun" && (
        <div className="grid grid-cols-[minmax(0,1fr)] gap-4">
          <Card>
            <p className="text-sm text-secondary">
              Crawls up to five pages of the saved source now, with its active recipe, and stores nothing. To try an edited recipe,
              use <strong>Dry-run this recipe</strong> on the Recipe tab.
            </p>
            <div className="mt-3 flex flex-wrap items-end gap-2">
              <div>
                <label className="field-label !text-xs" htmlFor="dry-pages">
                  Pages
                </label>
                <select
                  id="dry-pages"
                  className="input-field !min-h-[40px] w-24 text-sm"
                  value={dryPages}
                  onChange={(e) => setDryPages(Number(e.target.value))}
                >
                  {[1, 2, 3, 4, 5].map((n) => (
                    <option key={n} value={n}>
                      {n}
                    </option>
                  ))}
                </select>
              </div>
              <Button variant="outline" disabled={!!busy} loading={busy === "Dry run"} onClick={() => runDry(false)}>
                Run dry run
              </Button>
            </div>
          </Card>
          {busy === "Dry run" && <DryRunProgress pages={dryPages} />}
          {dryError && <ErrorBlock message="Dry run failed" detail={dryError} />}
          {dryReport && <DryRunReport report={dryReport} />}
        </div>
      )}

      {tab === "recipe" && (
        <div style={{ display: "grid", gap: "1rem" }}>
          <Card>
            <div
              style={{
                display: "flex",
                justifyContent: "space-between",
                gap: "0.5rem",
                flexWrap: "wrap",
                alignItems: "center",
              }}
            >
              <h2 style={{ margin: 0, fontSize: "1rem" }}>
                Extraction recipe
              </h2>
              <div style={{ display: "flex", gap: "0.4rem", flexWrap: "wrap" }}>
                <Button
                  size="sm"
                  variant="outline"
                  disabled={!!busy}
                  onClick={() =>
                    act("Generate recipe", () => generateRecipe(id))
                  }
                >
                  Queue AI generate
                </Button>
                <Button
                  size="sm"
                  variant="outline"
                  disabled={!!busy || !recipeJSON.trim()}
                  onClick={() =>
                    act("Test recipe", async () => {
                      let parsed: unknown;
                      try {
                        parsed = recipeJSON.trim()
                          ? JSON.parse(recipeJSON)
                          : undefined;
                      } catch {
                        throw new Error("Recipe JSON is invalid");
                      }
                      const r = await testRecipe(id, parsed, 3);
                      setTestReport(r);
                    })
                  }
                >
                  Test recipe
                </Button>
                <Button
                  size="sm"
                  variant="outline"
                  disabled={!!busy || !recipeJSON.trim()}
                  onClick={() =>
                    act("Validate recipe", () => validateRecipe(id, parseRecipe()))
                  }
                >
                  Validate
                </Button>
                <Button
                  size="sm"
                  variant="outline"
                  disabled={!!busy || !recipeJSON.trim()}
                  onClick={() => runDry(true)}
                >
                  Dry-run this recipe
                </Button>
                <Button
                  size="sm"
                  disabled={!!busy || !recipeJSON.trim()}
                  onClick={() =>
                    act("Activate recipe", () => activateRecipe(id, parseRecipe()))
                  }
                >
                  Save & activate
                </Button>
              </div>
            </div>
            <p
              style={{
                fontSize: "0.82rem",
                color: "var(--c-text-secondary)",
                margin: "0.5rem 0",
              }}
            >
              Install a deterministic recipe (JSON). Use{" "}
              <strong>Test recipe</strong> to dry-run against the live site
              without storing jobs. <strong>Queue AI generate</strong> emits{" "}
              <code>recipe.generate.v1</code> for the crawler (needs inference
              + events). For JSON API connectors, a recipe is optional — use{" "}
              <strong>Test extract</strong> above.
            </p>
            <textarea
              value={recipeJSON}
              onChange={(e) => setRecipeJSON(e.target.value)}
              placeholder='{"acquisition":"api", ...}'
              spellCheck={false}
              style={{
                width: "100%",
                minHeight: 280,
                fontFamily: "ui-monospace, monospace",
                fontSize: "0.78rem",
                padding: "0.6rem",
                border: "1px solid var(--c-border)",
                borderRadius: "var(--radius-sm)",
                boxSizing: "border-box",
              }}
            />
          </Card>

          {testReport && (
            <Card>
              <h2 style={{ marginTop: 0, fontSize: "1rem" }}>
                Test report{" "}
                {testReport.verified ? (
                  <StatusBadge variant="success" label="verified" size="sm" />
                ) : (
                  <StatusBadge variant="warning" label="not verified" size="sm" />
                )}
              </h2>
              <pre
                style={{
                  fontSize: "0.75rem",
                  overflow: "auto",
                  maxHeight: 420,
                  background: "var(--c-bg)",
                  padding: "0.75rem",
                  borderRadius: 4,
                }}
              >
                {JSON.stringify(testReport, null, 2)}
              </pre>
            </Card>
          )}

          {history.data && history.data.versions.length > 0 && (
            <Card padding={false}>
              <div style={{ padding: "0.75rem 1rem 0" }}>
                <h2 style={{ margin: 0, fontSize: "1rem" }}>Version history</h2>
              </div>
              <ScrollTable>
                <thead>
                  <tr>
                    <th>Ver</th>
                    <th>Status</th>
                    <th>Pass rate</th>
                    <th>Model</th>
                    <th>Created</th>
                    <th></th>
                  </tr>
                </thead>
                <tbody>
                  {history.data.versions.map((v) => (
                    <tr key={v.id}>
                      <td>v{v.version}</td>
                      <td>
                        <code>{v.status}</code>
                      </td>
                      <td>{(v.pass_rate * 100).toFixed(0)}%</td>
                      <td>{v.model || "—"}</td>
                      <td style={{ whiteSpace: "nowrap" }}>
                        {new Date(v.created_at).toLocaleString()}
                      </td>
                      <td>
                        {v.status !== "active" && (
                          <Button
                            size="sm"
                            variant="outline"
                            disabled={!!busy}
                            onClick={() => setDanger({ rollback: v.version })}
                          >
                            Rollback
                          </Button>
                        )}
                        <Button
                          size="sm"
                          variant="ghost"
                          onClick={() =>
                            setRecipeJSON(
                              JSON.stringify(v.recipe, null, 2),
                            )
                          }
                        >
                          Load
                        </Button>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </ScrollTable>
            </Card>
          )}
        </div>
      )}

      {tab === "runs" && (
        <Card padding={false}>
          <div
            style={{
              display: "flex",
              justifyContent: "space-between",
              padding: "0.75rem 1rem",
              alignItems: "center",
            }}
          >
            <h2 style={{ margin: 0, fontSize: "1rem" }}>Crawl runs</h2>
            {activeRun && (
              <Button
                size="sm"
                variant="outline"
                disabled={!!busy}
                onClick={() => act("Reset run", () => resetCrawlRun(id))}
              >
                Reset active run
              </Button>
            )}
          </div>
          {runRows.length === 0 ? (
            <p
              style={{
                color: "var(--c-text-secondary)",
                padding: "0 1rem 1rem",
              }}
            >
              No crawl runs yet.
            </p>
          ) : (
            <ScrollTable>
              <thead>
                <tr>
                  <th>ID</th>
                  <th>Status</th>
                  <th>Started</th>
                  <th>Found</th>
                  <th>Stored</th>
                  <th>Rejected</th>
                  <th>Error</th>
                </tr>
              </thead>
              <tbody>
                {runRows.map((r) => (
                  <tr key={r.id}>
                    <td>
                      <code>{r.id.slice(0, 10)}…</code>
                    </td>
                    <td>
                      <code>{r.status}</code>
                    </td>
                    <td style={{ whiteSpace: "nowrap" }}>
                      {r.started_at
                        ? new Date(r.started_at).toLocaleString()
                        : "—"}
                    </td>
                    <td>{r.jobs_found ?? 0}</td>
                    <td>{r.jobs_stored ?? 0}</td>
                    <td>{r.jobs_rejected ?? 0}</td>
                    <td style={{ maxWidth: 220 }}>
                      {r.error_code || r.error_message || ""}
                    </td>
                  </tr>
                ))}
              </tbody>
            </ScrollTable>
          )}
        </Card>
      )}
    </div>
  );
}

function SettingsForm({
  source,
  busy,
  onSave,
}: {
  source: {
    name?: string;
    country?: string;
    language?: string;
    crawl_interval_sec?: number;
    listing_path?: string;
    kinds?: string[];
    auto_approve?: boolean;
    frontier_enabled?: boolean;
    extraction_prompt_extension?: string;
    priority?: number;
  };
  busy: boolean;
  onSave: (body: UpdateSourceRequest, reason: string) => void;
}) {
  const [reason, setReason] = useState("");
  const [name, setName] = useState(source.name ?? "");
  const [country, setCountry] = useState(source.country ?? "");
  const [language, setLanguage] = useState(source.language ?? "en");
  const [interval, setInterval] = useState(source.crawl_interval_sec ?? 3600);
  const [priority, setPriority] = useState(source.priority ?? 1);
  const [listingPath, setListingPath] = useState(source.listing_path ?? "");
  const [kinds, setKinds] = useState((source.kinds ?? ["job"]).join(", "));
  const [autoApprove, setAutoApprove] = useState(!!source.auto_approve);
  const [frontier, setFrontier] = useState(!!source.frontier_enabled);
  const [promptExt, setPromptExt] = useState(
    source.extraction_prompt_extension ?? "",
  );

  return (
    <form
      onSubmit={(e) => {
        e.preventDefault();
        onSave({
          name: name.trim() || undefined,
          country: country.trim().toUpperCase() || undefined,
          language: language.trim() || undefined,
          crawl_interval_sec: interval,
          priority,
          listing_path: listingPath.trim(),
          kinds: kinds
            .split(",")
            .map((k) => k.trim())
            .filter(Boolean),
          auto_approve: autoApprove,
          frontier_enabled: frontier,
          extraction_prompt_extension: promptExt,
        }, reason);
      }}
    >
      <div
        className="grid grid-cols-1 gap-3 sm:grid-cols-2"
      >
        <div>
          <label style={{ fontSize: "0.8rem", fontWeight: 600 }}>Name</label>
          <input
            value={name}
            onChange={(e) => setName(e.target.value)}
            style={fieldStyle}
          />
        </div>
        <div>
          <label style={{ fontSize: "0.8rem", fontWeight: 600 }}>
            Country
          </label>
          <input
            value={country}
            onChange={(e) => setCountry(e.target.value)}
            style={fieldStyle}
          />
        </div>
        <div>
          <label style={{ fontSize: "0.8rem", fontWeight: 600 }}>
            Language
          </label>
          <input
            value={language}
            onChange={(e) => setLanguage(e.target.value)}
            style={fieldStyle}
          />
        </div>
        <div>
          <label style={{ fontSize: "0.8rem", fontWeight: 600 }}>
            Crawl interval (sec)
          </label>
          <input
            type="number"
            min={60}
            value={interval}
            onChange={(e) => setInterval(Number(e.target.value) || 3600)}
            style={fieldStyle}
          />
        </div>
        <div>
          <label htmlFor="src-priority" style={{ fontSize: "0.8rem", fontWeight: 600 }}>
            Priority
          </label>
          <select
            id="src-priority"
            value={priority}
            onChange={(e) => setPriority(Number(e.target.value))}
            style={fieldStyle}
          >
            {PRIORITIES.map(([v, l]) => (
              <option key={v} value={v}>
                {l}
              </option>
            ))}
          </select>
        </div>
        <div style={{ gridColumn: "1 / -1" }}>
          <label style={{ fontSize: "0.8rem", fontWeight: 600 }}>
            Listing path
          </label>
          <input
            value={listingPath}
            onChange={(e) => setListingPath(e.target.value)}
            placeholder="/jobs"
            style={fieldStyle}
          />
        </div>
        <div style={{ gridColumn: "1 / -1" }}>
          <label style={{ fontSize: "0.8rem", fontWeight: 600 }}>Kinds</label>
          <input
            value={kinds}
            onChange={(e) => setKinds(e.target.value)}
            style={fieldStyle}
          />
        </div>
        <div style={{ gridColumn: "1 / -1" }}>
          <label style={{ fontSize: "0.8rem", fontWeight: 600 }}>
            Extraction prompt extension
          </label>
          <textarea
            value={promptExt}
            onChange={(e) => setPromptExt(e.target.value)}
            rows={3}
            style={{ ...fieldStyle, fontFamily: "inherit" }}
          />
        </div>
      </div>
      <div style={{ margin: "0.75rem 0", display: "flex", gap: "1rem", flexWrap: "wrap" }}>
        <label style={{ fontSize: "0.85rem" }}>
          <input
            type="checkbox"
            checked={autoApprove}
            onChange={(e) => setAutoApprove(e.target.checked)}
          />{" "}
          Auto-approve
        </label>
        <label style={{ fontSize: "0.85rem" }}>
          <input
            type="checkbox"
            checked={frontier}
            onChange={(e) => setFrontier(e.target.checked)}
          />{" "}
          Frontier enabled
        </label>
      </div>
      <label className="sr-only" htmlFor="src-settings-reason">
        Reason
      </label>
      <input
        id="src-settings-reason"
        className="input-field mb-3 !min-h-[40px] text-sm"
        placeholder="Reason (optional, audit log)"
        value={reason}
        maxLength={500}
        onChange={(e) => setReason(e.target.value)}
      />
      <Button type="submit" disabled={busy}>
        {busy ? "Saving…" : "Save settings"}
      </Button>
    </form>
  );
}

function readPagination(recipe: Record<string, unknown> | null): { delay_ms: number; max_pages: number } {
  const list = (recipe?.list ?? {}) as Record<string, unknown>;
  const pg = (list.pagination ?? {}) as Record<string, unknown>;
  return {
    delay_ms: typeof pg.delay_ms === "number" ? pg.delay_ms : 0,
    max_pages: typeof pg.max_pages === "number" ? pg.max_pages : 0,
  };
}

/** Per-source rate limit and page cap, stored on the recipe (crawl-limits). */
function CrawlLimitsCard({
  sourceId,
  recipe,
  hasRecipe,
  onSaved,
}: {
  sourceId: string;
  recipe: Record<string, unknown> | null;
  hasRecipe: boolean;
  onSaved: () => void;
}) {
  const { toast } = useToast();
  const current = readPagination(recipe);
  const [delay, setDelay] = useState(String(current.delay_ms));
  const [maxPages, setMaxPages] = useState(current.max_pages ? String(current.max_pages) : "");
  const [reason, setReason] = useState("");
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    setDelay(String(current.delay_ms));
    setMaxPages(current.max_pages ? String(current.max_pages) : "");
  }, [current.delay_ms, current.max_pages]);

  const delayN = Number(delay);
  const pagesN = Number(maxPages);
  const delayErr = !/^\d+$/.test(delay) || delayN > 60000 ? "0 to 60000 ms." : null;
  const pagesErr = maxPages !== "" && (!/^\d+$/.test(maxPages) || pagesN < 1 || pagesN > 2000) ? "1 to 2000 pages." : null;

  const save = useMutation({
    mutationFn: () =>
      setCrawlLimits(
        sourceId,
        { delay_ms: delayN, ...(maxPages !== "" ? { max_pages: pagesN } : {}) },
        reason,
      ),
    onSuccess: () => {
      toast("Crawl limits saved as a new recipe version", { type: "success" });
      setReason("");
      setError(null);
      onSaved();
    },
    onError: (e) => setError(parseAdminError(e).message),
  });

  return (
    <Card title="Crawl limits">
      {!hasRecipe ? (
        <p className="text-sm text-secondary">
          This source has no recipe, so it uses the global crawl settings (per-host spacing, pages per slice). Install a recipe to give
          it its own limits.
        </p>
      ) : (
        <form
          noValidate
          onSubmit={(e) => {
            e.preventDefault();
            if (!delayErr && !pagesErr) save.mutate();
          }}
        >
          <p className="mb-3 text-sm text-secondary">
            Saved on the recipe as a new version, so a change can be rolled back from the history. The delay can only lengthen the
            crawler&apos;s per-host spacing, never shorten it.
          </p>
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <div>
              <label className="field-label" htmlFor="cl-delay">
                Delay between pages (ms)
              </label>
              <input
                id="cl-delay"
                inputMode="numeric"
                className="input-field"
                value={delay}
                aria-invalid={delayErr ? true : undefined}
                onChange={(e) => setDelay(e.target.value.trim())}
              />
              {delayErr ? <p className="field-error">{delayErr}</p> : <p className="field-hint">Per-source rate limit.</p>}
            </div>
            <div>
              <label className="field-label" htmlFor="cl-pages">
                Max pages per pass
              </label>
              <input
                id="cl-pages"
                inputMode="numeric"
                className="input-field"
                placeholder="200 (default)"
                value={maxPages}
                aria-invalid={pagesErr ? true : undefined}
                onChange={(e) => setMaxPages(e.target.value.trim())}
              />
              {pagesErr ? <p className="field-error">{pagesErr}</p> : <p className="field-hint">Empty keeps the current cap.</p>}
            </div>
          </div>
          <label className="sr-only" htmlFor="cl-reason">
            Reason
          </label>
          <input
            id="cl-reason"
            className="input-field mt-3 !min-h-[40px] text-sm"
            placeholder="Reason (optional, audit log)"
            value={reason}
            maxLength={500}
            onChange={(e) => setReason(e.target.value)}
          />
          {error && (
            <p className="field-error" role="alert">
              {error}
            </p>
          )}
          <Button type="submit" className="mt-3" disabled={!!delayErr || !!pagesErr} loading={save.isPending}>
            Save limits
          </Button>
        </form>
      )}
    </Card>
  );
}
