import { useCallback, useEffect, useId, useMemo, useRef, useState, type ReactNode } from 'react';
import { useQueryClient } from '@tanstack/react-query';
import clsx from 'clsx';
import {
  checkLink,
  deletePortfolioPhoto,
  photoFileProblem,
  PHOTO_ACCEPT,
  portfolioErrorCode,
  portfolioErrorKey,
  savePortfolio,
  uploadPortfolioPhoto,
  type Portfolio,
  type PortfolioLimits,
  type PortfolioPhoto,
  type PortfolioSave,
} from '@/api/portfolio';
import { Dialog } from '@/components/common/Dialog';
import { Button } from '@/components/ui/Button';
import { ErrorState } from '@/components/ui/States';
import { Spinner } from '@/components/ui/Spinner';
import { QUERY_KEYS } from '@/constants/queryKeys';
import { usePortfolio } from '@/hooks/usePortfolio';
import { useToast } from '@/hooks/useToast';
import { useI18n } from '@/i18n/I18nProvider';
import { fill } from '@/i18n/fill';
import type { StringKey } from '@/i18n/strings';

type WorkDraft = { key: string; title: string; where: string; when: string; description: string };
type LinkDraft = { key: string; url: string; label: string };
interface Draft {
  /** Photo ids in the order the person wants them shown. */
  order: string[];
  captions: Record<string, string>;
  work: WorkDraft[];
  links: LinkDraft[];
}

let keySeq = 0;
const newKey = (p: string) => `${p}-${++keySeq}`;

function draftFrom(p: Portfolio): Draft {
  return {
    order: p.photos.map((x) => x.id),
    captions: Object.fromEntries(p.photos.map((x) => [x.id, x.caption])),
    work: p.work.map((w) => ({
      key: newKey('w'),
      title: w.title,
      where: w.where,
      when: w.when,
      description: w.description,
    })),
    links: p.links.map((l) => ({ key: newKey('l'), url: l.url, label: l.label })),
  };
}

/** Keeps unsaved text; follows photos added or removed on the server. */
function mergeDraft(d: Draft, p: Portfolio): Draft {
  const live = new Set(p.photos.map((x) => x.id));
  const order = d.order.filter((id) => live.has(id));
  const captions: Record<string, string> = {};
  for (const ph of p.photos) {
    if (!order.includes(ph.id)) order.push(ph.id);
    captions[ph.id] = d.captions[ph.id] ?? ph.caption;
  }
  return { ...d, order, captions };
}

const blank = (s: string) => !s.trim();

function without<T>(rec: Record<string, T>, key: string): Record<string, T> {
  if (!(key in rec)) return rec;
  const next = { ...rec };
  delete next[key];
  return next;
}

/** Images never reach analytics: PostHog skips .ph-no-capture and its children. */
const NO_CAPTURE = 'ph-no-capture';

/**
 * "My work": photos of things the person made or did, past work and links.
 * Written for people who show skill with their hands (cooks, masons,
 * salonists, farm workers) on small phones: plain words, big targets.
 */
export function CVWorkTab() {
  const q = usePortfolio();
  const { t } = useI18n();

  if (q.isPending) {
    return (
      <p className="flex items-center gap-2 text-secondary" role="status">
        <Spinner size={18} /> {t('portfolio.loading')}
      </p>
    );
  }
  if (q.isError || !q.data) {
    return (
      <ErrorState
        title={t('portfolio.loadErrorTitle')}
        action={
          <Button variant="secondary" onClick={() => void q.refetch()} loading={q.isFetching}>
            {t('cta.tryAgain')}
          </Button>
        }
      >
        {t('portfolio.loadErrorBody')}
      </ErrorState>
    );
  }
  return <WorkEditor data={q.data} refetch={() => void q.refetch()} />;
}

function WorkEditor({ data, refetch }: { data: Portfolio; refetch: () => void }) {
  const { t } = useI18n();
  const { push: toast } = useToast();
  const queryClient = useQueryClient();
  const limits = data.limits;

  const [draft, setDraft] = useState<Draft>(() => draftFrom(data));
  const dirtyRef = useRef(false);
  const [dirty, setDirtyState] = useState(false);
  const setDirty = (v: boolean) => {
    dirtyRef.current = v;
    setDirtyState(v);
  };
  const [errors, setErrors] = useState<Record<string, StringKey>>({});
  const [saving, setSaving] = useState(false);
  const [saveError, setSaveError] = useState('');

  // New data (refetch, upload, delete): keep what the person typed.
  const seen = useRef(data);
  useEffect(() => {
    if (seen.current === data) return;
    seen.current = data;
    setDraft((d) => (dirtyRef.current ? mergeDraft(d, data) : draftFrom(data)));
  }, [data]);

  const edit = (fn: (d: Draft) => Draft) => {
    setDraft(fn);
    setDirty(true);
    setSaveError('');
  };

  const setCache = (fn: (p: Portfolio) => Portfolio) =>
    queryClient.setQueryData<Portfolio | null>(QUERY_KEYS.PORTFOLIO, (old) =>
      old ? fn(old) : old
    );

  // ── Signed photo URLs expire: on a load error, read fresh URLs (at most once a minute).
  const lastRefetch = useRef(0);
  const onImageError = useCallback(() => {
    const now = Date.now();
    if (now - lastRefetch.current < 60_000) return false;
    lastRefetch.current = now;
    refetch();
    return true;
  }, [refetch]);

  // ── Save ─────────────────────────────────────────────────────────
  function validate(): { body: PortfolioSave; errs: Record<string, StringKey> } {
    const errs: Record<string, StringKey> = {};
    const work: PortfolioSave['work'] = [];
    for (const w of draft.work) {
      if (blank(w.title) && blank(w.where) && blank(w.when) && blank(w.description)) continue;
      if (blank(w.title)) errs[`work:${w.key}`] = 'portfolio.work.errTitle';
      work.push({
        title: w.title.trim(),
        where: w.where.trim(),
        when: w.when.trim(),
        description: w.description.trim(),
      });
    }
    const links: PortfolioSave['links'] = [];
    for (const l of draft.links) {
      if (blank(l.url) && blank(l.label)) continue;
      const c = checkLink(l.url, limits.url_max);
      if (!c.ok) {
        errs[`link:${l.key}`] = c.error;
        continue;
      }
      links.push({ url: c.url, label: l.label.trim() });
    }
    const photos = draft.order.map((id) => ({ id, caption: (draft.captions[id] ?? '').trim() }));
    return { body: { photos, work, links }, errs };
  }

  async function save() {
    const { body, errs } = validate();
    setErrors(errs);
    if (Object.keys(errs).length > 0) {
      setSaveError(t('portfolio.fixErrors'));
      return;
    }
    setSaving(true);
    setSaveError('');
    try {
      const res = await savePortfolio(body);
      queryClient.setQueryData(QUERY_KEYS.PORTFOLIO, res);
      seen.current = res;
      setDraft(draftFrom(res));
      setDirty(false);
      toast(t('portfolio.saved'), 'success');
    } catch (err) {
      const msg = t(portfolioErrorKey(err));
      setSaveError(msg);
      if (portfolioErrorCode(err) === 'unknown_photo') refetch();
    } finally {
      setSaving(false);
    }
  }

  const photosById = useMemo(() => new Map(data.photos.map((p) => [p.id, p])), [data.photos]);
  const photos = draft.order
    .map((id) => photosById.get(id))
    .filter((p): p is PortfolioPhoto => !!p);

  return (
    <div className="space-y-8" data-testid="portfolio-tab">
      <header className="space-y-3">
        <h3 className="text-xl font-bold text-main">{t('portfolio.title')}</h3>
        <p className="max-w-prose text-main">{t('portfolio.intro')}</p>
        <p className="callout flex gap-2 text-secondary" data-testid="portfolio-privacy">
          <LockIcon />
          <span>{t('portfolio.privacy')}</span>
        </p>
      </header>

      <PhotoSection
        photos={photos}
        captions={draft.captions}
        limits={limits}
        onCaption={(id, v) => edit((d) => ({ ...d, captions: { ...d.captions, [id]: v } }))}
        onMove={(id, by) =>
          edit((d) => {
            const order = [...d.order];
            const i = order.indexOf(id);
            const j = i + by;
            if (i < 0 || j < 0 || j >= order.length) return d;
            [order[i], order[j]] = [order[j]!, order[i]!];
            return { ...d, order };
          })
        }
        onAdded={(photo) => {
          setCache((p) => ({ ...p, photos: [...p.photos, photo] }));
        }}
        onRemoved={(id) => setCache((p) => ({ ...p, photos: p.photos.filter((x) => x.id !== id) }))}
        onImageError={onImageError}
      />

      <WorkSection
        work={draft.work}
        limits={limits}
        errors={errors}
        onChange={(work) => edit((d) => ({ ...d, work }))}
        clearError={(k) => setErrors((e) => without(e, k))}
      />

      <LinkSection
        links={draft.links}
        limits={limits}
        errors={errors}
        onChange={(links) => edit((d) => ({ ...d, links }))}
        setError={(k, err) => setErrors((e) => (err ? { ...e, [k]: err } : without(e, k)))}
      />

      <div
        className={clsx(
          'flex flex-wrap items-center gap-3',
          // While there is something to save, the button stays in reach.
          dirty &&
            'sticky bottom-0 z-10 rounded-xl border border-muted bg-surface/95 px-4 pb-[calc(0.75rem+env(safe-area-inset-bottom))] pt-3 shadow-sticky backdrop-blur'
        )}
        data-testid="portfolio-save-bar"
      >
        <Button onClick={() => void save()} loading={saving} disabled={!dirty && !saving}>
          {saving ? t('portfolio.saving') : t('portfolio.save')}
        </Button>
        {saveError ? (
          <p className="field-error mt-0" role="alert">
            {saveError}
          </p>
        ) : dirty ? (
          <p className="text-sm text-secondary">{t('portfolio.unsaved')}</p>
        ) : null}
      </div>
    </div>
  );
}

// ── Photos ─────────────────────────────────────────────────────────

function PhotoSection({
  photos,
  captions,
  limits,
  onCaption,
  onMove,
  onAdded,
  onRemoved,
  onImageError,
}: {
  photos: PortfolioPhoto[];
  captions: Record<string, string>;
  limits: PortfolioLimits;
  onCaption: (id: string, v: string) => void;
  onMove: (id: string, by: -1 | 1) => void;
  onAdded: (p: PortfolioPhoto) => void;
  onRemoved: (id: string) => void;
  onImageError: () => boolean;
}) {
  const { t } = useI18n();
  const { push: toast } = useToast();
  const inputRef = useRef<HTMLInputElement>(null);
  const [progress, setProgress] = useState<{ n: number; total: number } | null>(null);
  const [uploadError, setUploadError] = useState('');
  const [enlarged, setEnlarged] = useState<{ photo: PortfolioPhoto; n: number } | null>(null);
  const [removing, setRemoving] = useState<{ photo: PortfolioPhoto; n: number } | null>(null);
  const [removeBusy, setRemoveBusy] = useState(false);
  const mb = Math.round(limits.max_photo_bytes / (1024 * 1024));
  const full = photos.length >= limits.max_photos;
  const headingId = useId();

  async function onFiles(list: FileList | null) {
    const files = Array.from(list ?? []);
    if (inputRef.current) inputRef.current.value = '';
    if (files.length === 0) return;
    setUploadError('');
    const room = Math.max(0, limits.max_photos - photos.length);
    if (room === 0) {
      setUploadError(t('portfolio.err.photoLimit'));
      return;
    }
    const take = files.slice(0, room);
    let added = 0;
    for (let i = 0; i < take.length; i++) {
      const file = take[i]!;
      const problem = photoFileProblem(file, limits);
      if (problem) {
        setUploadError(fill(t(problem), { mb }));
        break;
      }
      setProgress({ n: i + 1, total: take.length });
      try {
        onAdded(await uploadPortfolioPhoto(file));
        added++;
      } catch (err) {
        setUploadError(fill(t(portfolioErrorKey(err)), { mb }));
        break;
      }
    }
    setProgress(null);
    if (added > 0) toast(t('portfolio.photos.added'), 'success');
    if (files.length > room && added === take.length) setUploadError(t('portfolio.err.photoLimit'));
  }

  async function confirmRemove() {
    if (!removing) return;
    setRemoveBusy(true);
    try {
      await deletePortfolioPhoto(removing.photo.id);
      onRemoved(removing.photo.id);
      setRemoving(null);
      toast(t('portfolio.photos.removed'), 'success');
    } catch (err) {
      const code = portfolioErrorCode(err);
      toast(
        code === 'unauthenticated' || code === 'network'
          ? t(portfolioErrorKey(err))
          : t('portfolio.photos.removeFailed'),
        'error'
      );
    } finally {
      setRemoveBusy(false);
    }
  }

  return (
    <section aria-labelledby={headingId} className="space-y-4" data-testid="portfolio-photos">
      <div className="flex flex-wrap items-baseline justify-between gap-2">
        <h4 id={headingId} className="text-lg font-semibold text-main">
          {t('portfolio.photos.title')}
        </h4>
        <span className="text-sm tabular-nums text-secondary">
          {fill(t('portfolio.photos.count'), { n: photos.length, max: limits.max_photos })}
        </span>
      </div>

      {photos.length === 0 && <p className="text-secondary">{t('portfolio.photos.empty')}</p>}

      <ul
        className="grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-4"
        aria-label={t('portfolio.photos.title')}
      >
        {photos.map((p, i) => (
          <PhotoTile
            key={p.id}
            photo={p}
            n={i + 1}
            first={i === 0}
            last={i === photos.length - 1}
            caption={captions[p.id] ?? ''}
            captionMax={limits.caption_max}
            onCaption={(v) => onCaption(p.id, v)}
            onMove={(by) => onMove(p.id, by)}
            onOpen={() => setEnlarged({ photo: p, n: i + 1 })}
            onRemove={() => setRemoving({ photo: p, n: i + 1 })}
            onImageError={onImageError}
          />
        ))}
        {!full && (
          <li className="col-span-2 sm:col-span-1">
            <label
              className={clsx(
                'flex h-full min-h-[8.5rem] cursor-pointer flex-col items-center justify-center gap-2 rounded-xl border-2 border-dashed border-muted-strong bg-surface-muted px-3 py-4 text-center transition-colors hover:border-brand focus-within:border-brand focus-within:ring-2 focus-within:ring-focus',
                progress && 'pointer-events-none opacity-80'
              )}
              aria-busy={progress ? true : undefined}
            >
              {progress ? (
                <>
                  <Spinner size={28} />
                  <span className="font-semibold text-main" role="status">
                    {progress.total > 1
                      ? fill(t('portfolio.photos.uploadingMany'), progress)
                      : t('portfolio.photos.uploading')}
                  </span>
                </>
              ) : (
                <>
                  <CameraIcon />
                  <span className="font-semibold text-brand-ink">{t('portfolio.photos.add')}</span>
                </>
              )}
              <input
                ref={inputRef}
                type="file"
                accept={PHOTO_ACCEPT}
                multiple
                className="sr-only"
                disabled={!!progress}
                aria-describedby={`${headingId}-hint`}
                onChange={(e) => void onFiles(e.target.files)}
                data-testid="portfolio-photo-input"
              />
            </label>
          </li>
        )}
      </ul>
      <p id={`${headingId}-hint`} className="text-sm text-secondary">
        {full
          ? fill(t('portfolio.photos.full'), { max: limits.max_photos })
          : fill(t('portfolio.photos.addHint'), { mb })}
      </p>
      {uploadError && (
        <p className="field-error" role="alert" data-testid="portfolio-upload-error">
          {uploadError}
        </p>
      )}

      <Dialog
        open={!!enlarged}
        onClose={() => setEnlarged(null)}
        title={t('portfolio.photos.viewTitle')}
        size="xl"
      >
        {enlarged && (
          <figure className={NO_CAPTURE}>
            <SignedImage
              src={enlarged.photo.url}
              alt={
                (captions[enlarged.photo.id] ?? '').trim() ||
                fill(t('portfolio.photos.alt'), { n: enlarged.n })
              }
              className="mx-auto max-h-[70vh] w-auto max-w-full rounded-lg object-contain"
              width={enlarged.photo.width || undefined}
              height={enlarged.photo.height || undefined}
              onImageError={onImageError}
            />
            {(captions[enlarged.photo.id] ?? '').trim() && (
              <figcaption className="mt-3 text-main [overflow-wrap:anywhere]">
                {captions[enlarged.photo.id]}
              </figcaption>
            )}
          </figure>
        )}
        <div className="mt-4 flex justify-end">
          <Button variant="secondary" onClick={() => setEnlarged(null)}>
            {t('cta.close')}
          </Button>
        </div>
      </Dialog>

      <Dialog
        open={!!removing}
        onClose={() => !removeBusy && setRemoving(null)}
        title={t('portfolio.photos.removeTitle')}
        description={t('portfolio.photos.removeBody')}
      >
        {removing && (
          <div className={clsx(NO_CAPTURE, 'mb-4')}>
            <SignedImage
              src={removing.photo.thumb_url}
              alt={
                (captions[removing.photo.id] ?? '').trim() ||
                fill(t('portfolio.photos.alt'), { n: removing.n })
              }
              className="h-32 w-32 rounded-lg object-cover"
              onImageError={onImageError}
            />
          </div>
        )}
        <div className="flex flex-wrap justify-end gap-3">
          <Button variant="secondary" onClick={() => setRemoving(null)} disabled={removeBusy}>
            {t('cta.cancel')}
          </Button>
          <Button variant="danger" onClick={() => void confirmRemove()} loading={removeBusy}>
            {t('portfolio.photos.removeConfirm')}
          </Button>
        </div>
      </Dialog>
    </section>
  );
}

function PhotoTile({
  photo,
  n,
  first,
  last,
  caption,
  captionMax,
  onCaption,
  onMove,
  onOpen,
  onRemove,
  onImageError,
}: {
  photo: PortfolioPhoto;
  n: number;
  first: boolean;
  last: boolean;
  caption: string;
  captionMax: number;
  onCaption: (v: string) => void;
  onMove: (by: -1 | 1) => void;
  onOpen: () => void;
  onRemove: () => void;
  onImageError: () => boolean;
}) {
  const { t } = useI18n();
  const captionId = useId();
  const alt = caption.trim() || fill(t('portfolio.photos.alt'), { n });
  return (
    <li className="flex min-w-0 flex-col gap-2" data-testid="portfolio-photo">
      <button
        type="button"
        onClick={onOpen}
        aria-label={fill(t('portfolio.photos.open'), { n })}
        className={clsx(
          NO_CAPTURE,
          'block aspect-square w-full overflow-hidden rounded-xl bg-surface-muted focus:outline-none focus-visible:ring-2 focus-visible:ring-focus'
        )}
      >
        <SignedImage
          src={photo.thumb_url}
          alt={alt}
          className="h-full w-full object-cover"
          onImageError={onImageError}
        />
      </button>
      <label htmlFor={captionId} className="sr-only">
        {t('portfolio.photos.caption')} ({n})
      </label>
      <textarea
        id={captionId}
        value={caption}
        maxLength={captionMax}
        rows={2}
        placeholder={t('portfolio.photos.caption')}
        onChange={(e) => onCaption(e.target.value)}
        className="input-field min-h-[44px] resize-none px-3 py-2 text-sm"
        data-testid="portfolio-caption"
      />
      <div className="flex flex-wrap items-center justify-between gap-1">
        <span className="flex gap-1">
          <IconButton
            label={fill(t('portfolio.photos.moveEarlier'), { n })}
            disabled={first}
            onClick={() => onMove(-1)}
          >
            <path d="M15 18l-6-6 6-6" />
          </IconButton>
          <IconButton
            label={fill(t('portfolio.photos.moveLater'), { n })}
            disabled={last}
            onClick={() => onMove(1)}
          >
            <path d="M9 6l6 6-6 6" />
          </IconButton>
        </span>
        <IconButton
          label={fill(t('portfolio.photos.removeLabel'), { n })}
          onClick={onRemove}
          danger
        >
          <path d="M4 7h16M10 11v6M14 11v6M6 7l1 13h10l1-13M9 7V4h6v3" />
        </IconButton>
      </div>
    </li>
  );
}

/**
 * A signed photo. When it fails (most often an expired signature), ask the
 * parent for fresh URLs once; if that does not help, say so in words.
 */
function SignedImage({
  src,
  alt,
  className,
  width,
  height,
  onImageError,
}: {
  src: string;
  alt: string;
  className?: string;
  width?: number;
  height?: number;
  onImageError: () => boolean;
}) {
  const { t } = useI18n();
  const [failedSrc, setFailedSrc] = useState('');
  if (failedSrc && failedSrc === src) {
    return (
      <span
        className={clsx(
          NO_CAPTURE,
          'flex h-full min-h-[6rem] w-full items-center justify-center p-2 text-center text-sm text-secondary'
        )}
        role="img"
        aria-label={alt}
      >
        {t('portfolio.photos.broken')}
      </span>
    );
  }
  return (
    <img
      src={src}
      alt={alt}
      loading="lazy"
      decoding="async"
      width={width}
      height={height}
      referrerPolicy="no-referrer"
      className={clsx(NO_CAPTURE, className)}
      onError={() => {
        if (!onImageError()) setFailedSrc(src);
      }}
    />
  );
}

// ── Past work ──────────────────────────────────────────────────────

function WorkSection({
  work,
  limits,
  errors,
  onChange,
  clearError,
}: {
  work: WorkDraft[];
  limits: PortfolioLimits;
  errors: Record<string, StringKey>;
  onChange: (w: WorkDraft[]) => void;
  clearError: (k: string) => void;
}) {
  const { t } = useI18n();
  const headingId = useId();
  const full = work.length >= limits.max_work;
  const set = (key: string, patch: Partial<WorkDraft>) => {
    onChange(work.map((w) => (w.key === key ? { ...w, ...patch } : w)));
    if (patch.title !== undefined) clearError(`work:${key}`);
  };
  return (
    <section aria-labelledby={headingId} className="space-y-4" data-testid="portfolio-work">
      <div>
        <h4 id={headingId} className="text-lg font-semibold text-main">
          {t('portfolio.work.title')}
        </h4>
        <p className="mt-1 text-secondary">{t('portfolio.work.intro')}</p>
      </div>
      {work.length === 0 && <p className="text-secondary">{t('portfolio.work.empty')}</p>}
      <ol className="space-y-4">
        {work.map((w, i) => {
          const err = errors[`work:${w.key}`];
          return (
            <li key={w.key} className="rounded-xl border border-muted bg-surface p-4">
              <fieldset className="min-w-0 space-y-3">
                <legend className="mb-1 text-sm font-semibold text-secondary">
                  {fill(t('portfolio.work.entry'), { n: i + 1 })}
                </legend>
                <TextInput
                  label={t('portfolio.work.what')}
                  value={w.title}
                  max={limits.title_max}
                  placeholder={t('portfolio.work.whatPlaceholder')}
                  error={err ? t(err) : ''}
                  onChange={(v) => set(w.key, { title: v })}
                />
                <div className="grid gap-3 sm:grid-cols-2">
                  <TextInput
                    label={t('portfolio.work.where')}
                    value={w.where}
                    max={limits.where_max}
                    placeholder={t('portfolio.work.wherePlaceholder')}
                    onChange={(v) => set(w.key, { where: v })}
                  />
                  <TextInput
                    label={t('portfolio.work.when')}
                    value={w.when}
                    max={limits.when_max}
                    placeholder={t('portfolio.work.whenPlaceholder')}
                    onChange={(v) => set(w.key, { when: v })}
                  />
                </div>
                <TextInput
                  label={t('portfolio.work.description')}
                  value={w.description}
                  max={limits.description_max}
                  placeholder={t('portfolio.work.descriptionPlaceholder')}
                  multiline
                  onChange={(v) => set(w.key, { description: v })}
                />
                <Button
                  variant="ghost"
                  className="text-danger-ink"
                  onClick={() => {
                    onChange(work.filter((x) => x.key !== w.key));
                    clearError(`work:${w.key}`);
                  }}
                >
                  {t('portfolio.work.remove')}
                </Button>
              </fieldset>
            </li>
          );
        })}
      </ol>
      {full ? (
        <p className="text-sm text-secondary">
          {fill(t('portfolio.work.full'), { max: limits.max_work })}
        </p>
      ) : (
        <Button
          variant="secondary"
          onClick={() =>
            onChange([
              ...work,
              { key: newKey('w'), title: '', where: '', when: '', description: '' },
            ])
          }
        >
          <PlusIcon /> {t('portfolio.work.add')}
        </Button>
      )}
    </section>
  );
}

// ── Links ──────────────────────────────────────────────────────────

function LinkSection({
  links,
  limits,
  errors,
  onChange,
  setError,
}: {
  links: LinkDraft[];
  limits: PortfolioLimits;
  errors: Record<string, StringKey>;
  onChange: (l: LinkDraft[]) => void;
  setError: (k: string, e: StringKey | null) => void;
}) {
  const { t } = useI18n();
  const headingId = useId();
  const full = links.length >= limits.max_links;
  const set = (key: string, patch: Partial<LinkDraft>) =>
    onChange(links.map((l) => (l.key === key ? { ...l, ...patch } : l)));
  const check = (l: LinkDraft) => {
    if (blank(l.url) && blank(l.label)) return setError(`link:${l.key}`, null);
    const c = checkLink(l.url, limits.url_max);
    setError(`link:${l.key}`, c.ok ? null : c.error);
  };
  return (
    <section aria-labelledby={headingId} className="space-y-4" data-testid="portfolio-links">
      <div>
        <h4 id={headingId} className="text-lg font-semibold text-main">
          {t('portfolio.links.title')}
        </h4>
        <p className="mt-1 text-secondary">{t('portfolio.links.intro')}</p>
      </div>
      {links.length === 0 && <p className="text-secondary">{t('portfolio.links.empty')}</p>}
      <ol className="space-y-4">
        {links.map((l, i) => {
          const err = errors[`link:${l.key}`];
          const parsed = l.url.trim() ? checkLink(l.url, limits.url_max) : null;
          const href = parsed?.ok ? parsed.url : '';
          return (
            <li key={l.key} className="rounded-xl border border-muted bg-surface p-4">
              <fieldset className="min-w-0 space-y-3">
                <legend className="mb-1 text-sm font-semibold text-secondary">
                  {fill(t('portfolio.links.entry'), { n: i + 1 })}
                </legend>
                <TextInput
                  label={t('portfolio.links.url')}
                  value={l.url}
                  max={limits.url_max}
                  type="url"
                  inputMode="url"
                  placeholder={t('portfolio.links.urlPlaceholder')}
                  error={err ? t(err) : ''}
                  onChange={(v) => {
                    set(l.key, { url: v });
                    if (err) setError(`link:${l.key}`, null);
                  }}
                  onBlur={() => check(l)}
                />
                <TextInput
                  label={t('portfolio.links.label')}
                  value={l.label}
                  max={limits.label_max}
                  placeholder={t('portfolio.links.labelPlaceholder')}
                  onChange={(v) => set(l.key, { label: v })}
                />
                {href && !err && (
                  <a
                    href={href}
                    target="_blank"
                    rel="nofollow noopener noreferrer"
                    className="link inline-flex min-h-[44px] items-center break-all text-sm"
                  >
                    {l.label.trim() ? `${l.label.trim()} (${new URL(href).host})` : href}
                  </a>
                )}
                <div>
                  <Button
                    variant="ghost"
                    className="text-danger-ink"
                    onClick={() => {
                      onChange(links.filter((x) => x.key !== l.key));
                      setError(`link:${l.key}`, null);
                    }}
                  >
                    {t('portfolio.links.remove')}
                  </Button>
                </div>
              </fieldset>
            </li>
          );
        })}
      </ol>
      {full ? (
        <p className="text-sm text-secondary">
          {fill(t('portfolio.links.full'), { max: limits.max_links })}
        </p>
      ) : (
        <Button
          variant="secondary"
          onClick={() => onChange([...links, { key: newKey('l'), url: '', label: '' }])}
        >
          <PlusIcon /> {t('portfolio.links.add')}
        </Button>
      )}
    </section>
  );
}

// ── Small parts ────────────────────────────────────────────────────

function TextInput({
  label,
  value,
  max,
  placeholder,
  error,
  multiline,
  type = 'text',
  inputMode,
  onChange,
  onBlur,
}: {
  label: string;
  value: string;
  max: number;
  placeholder?: string;
  error?: string;
  multiline?: boolean;
  type?: 'text' | 'url';
  inputMode?: 'text' | 'url';
  onChange: (v: string) => void;
  onBlur?: () => void;
}) {
  const { t } = useI18n();
  const id = useId();
  const left = max - value.length;
  const describedBy = error ? `${id}-err` : left <= 20 ? `${id}-left` : undefined;
  const common = {
    id,
    value,
    maxLength: max,
    placeholder,
    'aria-invalid': error ? true : undefined,
    'aria-describedby': describedBy,
    onBlur,
  } as const;
  return (
    <div className="min-w-0">
      <label htmlFor={id} className="field-label">
        {label}
      </label>
      {multiline ? (
        <textarea
          {...common}
          rows={3}
          className="input-field"
          onChange={(e) => onChange(e.target.value)}
        />
      ) : (
        <input
          {...common}
          type={type}
          inputMode={inputMode}
          autoCapitalize={type === 'url' ? 'none' : undefined}
          autoCorrect={type === 'url' ? 'off' : undefined}
          spellCheck={type === 'url' ? false : undefined}
          className="input-field"
          onChange={(e) => onChange(e.target.value)}
        />
      )}
      {error ? (
        <p id={`${id}-err`} className="field-error" role="alert">
          {error}
        </p>
      ) : left <= 20 ? (
        <p id={`${id}-left`} className="field-hint">
          {fill(t('portfolio.charsLeft'), { n: left })}
        </p>
      ) : null}
    </div>
  );
}

function IconButton({
  label,
  onClick,
  disabled,
  danger,
  children,
}: {
  label: string;
  onClick: () => void;
  disabled?: boolean;
  danger?: boolean;
  children: ReactNode;
}) {
  return (
    <button
      type="button"
      aria-label={label}
      title={label}
      disabled={disabled}
      onClick={onClick}
      className={clsx(
        'grid h-11 w-11 place-items-center rounded-full border border-muted bg-surface transition-colors hover:border-main focus:outline-none focus-visible:ring-2 focus-visible:ring-focus disabled:cursor-not-allowed disabled:opacity-40',
        danger ? 'text-danger-ink' : 'text-main'
      )}
    >
      <svg
        className="h-5 w-5"
        viewBox="0 0 24 24"
        fill="none"
        stroke="currentColor"
        strokeWidth="2"
        strokeLinecap="round"
        strokeLinejoin="round"
        aria-hidden="true"
      >
        {children}
      </svg>
    </button>
  );
}

function CameraIcon() {
  return (
    <svg
      className="h-9 w-9 text-brand-ink"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.75"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <path d="M4 8h3l2-3h6l2 3h3a1 1 0 0 1 1 1v10a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1V9a1 1 0 0 1 1-1Z" />
      <circle cx="12" cy="13.5" r="3.5" />
    </svg>
  );
}

function PlusIcon() {
  return (
    <svg
      className="h-5 w-5"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="2"
      strokeLinecap="round"
      aria-hidden="true"
    >
      <path d="M12 5v14M5 12h14" />
    </svg>
  );
}

function LockIcon() {
  return (
    <svg
      className="mt-0.5 h-5 w-5 shrink-0"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.75"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <rect x="5" y="11" width="14" height="9" rx="2" />
      <path d="M8 11V8a4 4 0 0 1 8 0v3" />
    </svg>
  );
}
