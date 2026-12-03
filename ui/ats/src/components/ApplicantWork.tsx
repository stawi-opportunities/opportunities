import { useCallback, useEffect, useRef, useState } from "react";
import { api, toRpcError, type ApplicantPortfolio } from "../api";
import { Dialog } from "./Dialog";
import { EmptyState, ErrorState, SkeletonList } from "./ui";

/** Images never reach analytics: PostHog skips .ph-no-capture and its children. */
const NO_CAPTURE = "ph-no-capture";

/** The real destination host, shown next to a free-text label so a label cannot disguise where a link goes. */
function linkHost(url: string): string {
  try {
    return new URL(url).host;
  } catch {
    return url;
  }
}

/** Codes that mean "not here yet" (backend not shipped, no consent, matching down), not a fault. */
const QUIET = new Set(["unimplemented", "not_found", "unavailable", "failed_precondition"]);

type Load =
  | { state: "loading" }
  | { state: "ready"; data: ApplicantPortfolio }
  | { state: "quiet" }
  | { state: "error" };

/**
 * "Their work": the photos, past work and links an applicant chose to show.
 * Opened from a pipeline card whose application carries consent. Photo URLs
 * are signed for 15 minutes, so the dialog reads them fresh each time it opens.
 */
export function ApplicantWorkDialog({
  applicationId,
  name,
  onClose,
}: {
  applicationId: string | null;
  name: string;
  onClose: () => void;
}) {
  const [load, setLoad] = useState<Load>({ state: "loading" });
  const [enlarged, setEnlarged] = useState<number | null>(null);
  const seq = useRef(0);
  const refetchedFor = useRef("");

  const fetchIt = useCallback(async (id: string) => {
    const mine = ++seq.current;
    setLoad({ state: "loading" });
    try {
      const data = await api.getApplicantPortfolio(id);
      if (mine === seq.current) setLoad({ state: "ready", data });
    } catch (e) {
      if (mine !== seq.current) return;
      setLoad(QUIET.has(toRpcError(e).code) ? { state: "quiet" } : { state: "error" });
    }
  }, []);

  useEffect(() => {
    setEnlarged(null);
    refetchedFor.current = "";
    if (applicationId) void fetchIt(applicationId);
  }, [applicationId, fetchIt]);

  // A photo that fails to load most likely has an expired signature: read
  // fresh URLs once per opening.
  const onImageError = () => {
    if (!applicationId || refetchedFor.current === applicationId) return;
    refetchedFor.current = applicationId;
    void fetchIt(applicationId);
  };

  const data = load.state === "ready" ? load.data : null;
  const empty = data && data.photos.length === 0 && data.work.length === 0 && data.links.length === 0;
  const big = data && enlarged !== null ? data.photos[enlarged] : undefined;

  return (
    <Dialog open={!!applicationId} title={`Their work: ${name}`} onClose={onClose} sheet>
      <div className="pb-4" data-testid="their-work">
        {load.state === "loading" && <SkeletonList rows={2} label="Loading their work" />}
        {load.state === "quiet" && <p className="text-secondary">Their work is not available yet.</p>}
        {load.state === "error" && (
          <ErrorState message="We could not load their work." onRetry={() => applicationId && void fetchIt(applicationId)} />
        )}
        {empty && <EmptyState title="They have not added any work yet." />}
        {data && !empty && (
          <div className="flex flex-col gap-6">
            {big ? (
              <figure className={NO_CAPTURE}>
                <img
                  src={big.url}
                  alt={big.caption || `Work photo ${(enlarged ?? 0) + 1}`}
                  className={`${NO_CAPTURE} mx-auto max-h-[60dvh] w-auto max-w-full rounded-lg object-contain`}
                  width={big.width || undefined}
                  height={big.height || undefined}
                  referrerPolicy="no-referrer"
                  onError={onImageError}
                />
                {big.caption && <figcaption className="mt-2 text-main [overflow-wrap:anywhere]">{big.caption}</figcaption>}
                <button type="button" className="btn-secondary btn-sm mt-3" onClick={() => setEnlarged(null)} data-autofocus>
                  Back to all photos
                </button>
              </figure>
            ) : (
              data.photos.length > 0 && (
                <section aria-label="Photos">
                  <ul className="grid grid-cols-2 gap-2 sm:grid-cols-3">
                    {data.photos.map((p, i) => (
                      <li key={p.id || i} className="min-w-0">
                        <button
                          type="button"
                          className={`${NO_CAPTURE} block aspect-square w-full overflow-hidden rounded-lg bg-surface-muted focus:outline-none focus-visible:ring-2 focus-visible:ring-focus`}
                          aria-label={`Open photo ${i + 1}${p.caption ? `: ${p.caption}` : ""}`}
                          onClick={() => setEnlarged(i)}
                        >
                          <img
                            src={p.thumb_url}
                            alt={p.caption || `Work photo ${i + 1}`}
                            loading="lazy"
                            decoding="async"
                            referrerPolicy="no-referrer"
                            className={`${NO_CAPTURE} h-full w-full object-cover`}
                            onError={onImageError}
                          />
                        </button>
                        {p.caption && <p className="mt-1 line-clamp-2 text-sm text-secondary [overflow-wrap:anywhere]">{p.caption}</p>}
                      </li>
                    ))}
                  </ul>
                </section>
              )
            )}

            {!big && data.work.length > 0 && (
              <section aria-labelledby="their-work-past">
                <h3 id="their-work-past" className="text-lg">
                  Past work
                </h3>
                <ul className="mt-2 flex flex-col gap-3">
                  {data.work.map((w, i) => (
                    <li key={i} className="rounded-lg bg-surface-muted p-3">
                      <p className="font-semibold [overflow-wrap:anywhere]">{w.title}</p>
                      {(w.where || w.when) && (
                        <p className="text-sm text-secondary [overflow-wrap:anywhere]">{[w.where, w.when].filter(Boolean).join(" · ")}</p>
                      )}
                      {w.description && <p className="mt-1 whitespace-pre-line [overflow-wrap:anywhere]">{w.description}</p>}
                    </li>
                  ))}
                </ul>
              </section>
            )}

            {!big && data.links.length > 0 && (
              <section aria-labelledby="their-work-links">
                <h3 id="their-work-links" className="text-lg">
                  Links
                </h3>
                <ul className="mt-2 flex flex-col gap-1">
                  {data.links.map((l, i) => (
                    <li key={i}>
                      <a
                        href={l.url}
                        target="_blank"
                        rel="nofollow noopener noreferrer"
                        className="link inline-flex min-h-[44px] items-center break-all"
                      >
                        {l.label ? `${l.label} (${linkHost(l.url)})` : l.url}
                      </a>
                    </li>
                  ))}
                </ul>
              </section>
            )}
          </div>
        )}
      </div>
    </Dialog>
  );
}
