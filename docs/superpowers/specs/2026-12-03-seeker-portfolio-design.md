# Seeker portfolio ("My work") — design

Status: decided by the implementing agent while the owner was away (owner
asked for decisions to be recorded). Date: 2026-12-03.

## Why

Many Stawi CV seekers are informal workers — cooks, masons, salonists, house
helps, farm workers — with no CV. A photo of a finished hairstyle, a built
wall, a meal or a farm is their portfolio. The owner asked that applicants can
showcase their profile with their own pictures, past work and links, and that
employers (companies and household posters, who manage applicants in the Hire
ATS) see it when reviewing an application.

## Goals

- Seeker: a simple, mobile-first "My work" section in the CV area: up to 12
  photos with short captions, past-work entries (title, where, when, short
  description), and links (http/https only).
- Employer: in Hire, the applicant card shows "Their work" (photos, past work,
  links) for applications to that employer's own jobs.
- Privacy: photos are private by default; only the owner and employers the
  seeker applied to (with consent) can load them, through short-lived signed
  URLs. EXIF/GPS metadata is always stripped.

## Non-goals

- Public profile pages, SEO, sitemaps, JSON-LD: the portfolio never appears on
  any anonymous surface.
- Video, documents or audio in the portfolio.
- Automated image moderation (nothing exists in the platform to reuse).
- Feeding portfolio text into matching (see "Left out").

## Anti-goals

- Leaking a seeker's home location through photo metadata.
- Any employer (or anonymous visitor) loading a photo of a seeker who never
  applied to them.
- A UI that breaks on Pages before the backend is deployed.

## Approaches considered

1. **Matching service owns the portfolio; private R2 bucket; HMAC-signed
   URLs served by matching (chosen).** Matching already owns the candidate
   profile, the CV upload path, the `/me/*` seeker API, the private product R2
   archive bucket, and the `/_internal/talent*` service-caller channel the ATS
   uses. Signed URLs are required because the browser auth runtime
   (`@stawi/auth-runtime`) only returns parsed JSON — it cannot fetch image
   bytes with the bearer token, so `<img src>` needs a capability URL.
2. **Platform files service (antinvestor FilesService) with
   `GetSignedDownloadUrl` / `GrantAccess`.** Rejected for now: the employer
   read path would depend on the files service's ACL semantics for a third
   party (the employer) that cannot be exercised in tests here, and the CV
   path already falls back to the R2 archive when the files client is missing.
   Can be revisited by swapping the `ObjectStore` implementation.
3. **ATS stores a copy of the portfolio per application.** Rejected: copies a
   seeker's photos into every employer's tenant, removal/moderation would have
   to chase copies, and the ATS deliberately keeps "profile_id only — no CRM
   copy".

## Design

### Data (matching DB, gorm AutoMigrate)

`candidate_portfolio_items` (`portfolio.Item`, `domain.BaseModel`): one row
per photo, work entry or link, discriminated by `kind`
(`photo|work|link`), keyed by `profile_id` (the JWT `sub`; equals the ATS
`Application.profile_id`). Columns: `position`, `caption`, `title`, `place`,
`period`, `description`, `url`, `label`, photo metadata (`object_key`,
`thumb_key`, `width`, `height`, `size_bytes`, `content_hash`),
`moderated_at`, `moderation_note`. Soft-delete via `deleted_at`. Index on
`(profile_id, kind, position)`.

### Limits (server-enforced; the UI mirrors them)

| What | Limit |
|---|---|
| Photos | 12 live per seeker |
| Photo upload | ≤ 5 MB, JPEG/PNG/WebP sniffed from the bytes (not the header), ≥ 64 px each side; ≤ 12 megapixels, ≤ 6 megapixels for CMYK JPEG, progressive JPEG and 16-bit images; one decode at a time per process |
| Stored photo | re-encoded JPEG q82, long side ≤ 1600 px; thumbnail long side ≤ 480 px |
| Upload rate | 30 upload attempts per seeker per hour, recorded before decoding: files that fail to decode and photos deleted later count |
| Captions | ≤ 140 chars |
| Work entries | 20; title ≤ 100 (required), where ≤ 100, when ≤ 40 (free text, e.g. "2019–2022"), description ≤ 600 |
| Links | 10; URL ≤ 500, `http`/`https` only, a host, no user:password; label ≤ 80 |

Text is trimmed, control characters removed, and stored as plain text (the
UIs render it as text, never HTML).

### Images

Decode (stdlib JPEG/PNG + `golang.org/x/image/webp`), apply the EXIF
orientation (phone photos), resize, re-encode to JPEG. The resize avoids
`x/image/draw` kernels at full size (their scratch buffer is 32 bytes per
destination-width × source-height, over 150 MB for 12 MP): a large reduction
goes bilinear to twice the target and then a 2×2 box average, a small one
bilinear directly; the 480 px thumbnail uses Catmull-Rom from the 1600 px
image. Re-encoding from decoded pixels drops every metadata segment (EXIF, GPS,
XMP, ICC, comments) by construction; a test asserts the stored bytes carry no
APP1/Exif segment and no GPS marker. `image.DecodeConfig` runs before full
decode to refuse decompression bombs.

Memory, measured by `TestProcessImage_PeakMemory` with the garbage collector
off (bytes allocated, an upper bound on the peak heap) on Pillow fixtures at
each budget's limit: 12 MP baseline JPEG 72 MB, 12 MP RGBA PNG 101 MB, 6 MP
CMYK JPEG 68 MB, 6 MP progressive JPEG 66 MB, 6 MP 16-bit PNG 34 MB. The test
fails above 150 MB. One decode runs at a time per process.

Deploy: matching's memory limit is 1 GiB (Cloud Run `stawi-prod.tfvars`
`memory = "1Gi"`; the k3s `feat/platform` release.yaml limit is 1Gi with a
256Mi request). Neither sets `GOMEMLIMIT`; recommended `GOMEMLIMIT=800MiB`
so the GC works harder before the container limit, leaving headroom for one
photo decode (≤ ~100 MB) beside CV parsing.

### Row-level security

`candidate_portfolio_items` has forced RLS (migration
`20261203_0036_portfolio_rls.sql`, pinned by `tests/schema`), the same model as
`candidate_match_feedback`. Every repository query runs in a transaction bound
with `set_config(..., true)`:

- `stawi.portfolio_owner = <profile id>`: read and write that profile's rows
  (seeker routes);
- `stawi.portfolio_scope = 'service'`: read every row, write none (the Hire
  view and photo serving);
- `stawi.portfolio_scope = 'admin'`: read and update every row (moderation);
- no binding: no rows.

### Storage

An `archive.ObjectStore` (`PutObject` → reference, `GetObject`,
`DeleteObject`) with two implementations, picked at boot:

1. **Dedicated private R2 bucket** `PORTFOLIO_BUCKET` (never the CV archive
   bucket) when it and the R2 credentials are set. Keys:
   `portfolio/<sha256(profile_id)[:24]>/<photo_id>/full.jpg` and
   `.../thumb.jpg` — no profile id or file name in the key. Lifecycle:
   private, no public access, no expiry rule (objects are deleted explicitly
   when the seeker or a moderator removes a photo), abort incomplete
   multipart uploads.
2. **Platform files service** (`FILE_SERVICE_URI`, what production matching
   is configured with today — it has no R2 credentials): private media,
   uploaded with matching's service token (matching owns the media), the
   seeker's profile id as `accessor_id`, read back with `GetContent`, removed
   with a hard `DeleteContent`. Reference: `files:<media_id>`.

Discovery while building: production matching has `FILE_SERVICE_URI` but no
R2 variables, so approach 2 from "Approaches" came back as the production
path. Matching still serves every byte itself (the files service is only
storage), so the employer-ACL concern above does not arise: the files service
only ever sees matching's own token. Not verifiable here: that the files
service lets the uploading service read its own private media back (its
`CanViewFile` should allow the owner). Check after deploy; if it does not,
give matching the R2 variables.

Removed (not moderated) photo rows and upload-attempt rows older than the
rate window are purged on the seeker's next upload. Deleting or moderating a
photo deletes both objects (best effort; the row is
the source of truth and a removed row is never served).

### Serving

`GET /portfolio/photos/{id}/{variant}?exp=<unix>&sig=<hex>` on matching,
unauthenticated but HMAC-SHA256-signed over `id|variant|exp`, 15-minute TTL.
Every fetch re-checks the row is live (removed/moderated → 404 even with a
valid signature). Response headers: `Content-Type: image/jpeg`,
`Cache-Control: private, max-age=600`, `X-Content-Type-Options: nosniff`,
`Content-Disposition: inline`, `X-Robots-Tag: noindex, nofollow`,
`Referrer-Policy: no-referrer`, `Cross-Origin-Resource-Policy: cross-origin`.
Signing key: a dedicated `PORTFOLIO_URL_SIGNING_KEY` (at least 32 bytes,
stored via SOPS in the deploy repo); the working key is HMAC(key, label
`stawi-portfolio-photo-url-v1`). It is never derived from another secret:
reuse would mix purposes and tie photo links to unrelated rotations.
Without it the feature is off: `GET /me/portfolio` answers 404 (the seeker
tab stays hidden), every other portfolio route 503 (Hire shows "not available
yet"). URL base: `PORTFOLIO_PHOTO_BASE_URL`
(default `https://api.stawi.org/matching`, the gateway path the SPA uses).

Trade-off recorded: a signed URL is a bearer capability for up to 15 minutes;
an employer who copies it can share it for that long. Accepted (same as any
signed-URL scheme) and bounded by the TTL.

### Seeker API (matching, `CandidateAuth`)

- `GET /me/portfolio` → `{photos:[{id,caption,width,height,url,thumb_url}],
  work:[{id,title,where,when,description}], links:[{id,url,label}],
  limits:{...}}`
- `PUT /me/portfolio` body `{photos:[{id,caption}], work:[{title,where,when,description}], links:[{url,label}]}`:
  work and links are replaced as a whole; photos only get caption + order
  (array order) — photos missing from the list keep their place after the
  listed ones. Returns the GET shape. Errors: problem JSON with `code`
  (`invalid_link`, `too_many_links`, `too_many_work`, `invalid_work`,
  `unknown_photo`, ...).
- `PUT /me/portfolio/photos` multipart field `file` (the auth runtime's
  `upload()` only does PUT + `file`) → 201 `{photo}`. Errors: 413
  `too_large`, 415 `unsupported_type`, 422 `invalid_image` / `photo_limit`,
  429 `rate_limited`, 503 `storage_unavailable`.
- `DELETE /me/portfolio/photos/{id}` → 204.

### Employer path

- Matching `GET /_internal/portfolio?profile_id=` behind
  `RequireServiceCaller` with the same caller list as talent
  (`TALENT_SERVICE_CALLERS`, default `service_ats`), returning the GET shape
  without limits.
- ATS RPC `GetApplicantPortfolio{application_id}` (permission
  `ats_application_view`): loads the application in the caller's
  tenant/partition (another employer gets NOT_FOUND), then requires an actual
  application, else FAILED_PRECONDITION: the candidate applied themselves
  (source `apply_form`, consent recorded) and the application is active or
  hired. A profile a recruiter typed in or added from the discoverable talent
  pool shares no photos (owner decision 2026-12-03: photos only on an actual
  application); when that candidate applies, the application becomes
  `apply_form` and shares from then on. Withdrawn and rejected applications
  stop sharing. Then it asks matching. Matching down → UNAVAILABLE.

### Moderation

`GET /_admin/portfolio?profile_id=` and `DELETE /_admin/portfolio/items/{id}`
(query `note`; works for photos, work entries and links). A removed item
cannot be added back: the same photo (re-encoding is deterministic, so the
same content hash), link URL or work entry is refused with
`removed_by_moderation`. behind `RequireAdmin`: soft-deletes the row, sets
`moderated_at` + note, deletes the objects. No admin UI in this change (API
first; the admin app can call it later).

### UI

- Seeker (`ui/app`, CV hub): new "My work" tab. Photo grid (2 columns at
  360 px), add photo (camera/gallery via `accept="image/jpeg,image/png,image/webp"`),
  caption inline, remove; past-work list with add/edit/remove; links list with
  validation; one Save for text. Images carry `ph-no-capture`, `alt` from the
  caption. Strings go through the i18n catalog (English shipped; keys ready
  for Swahili). If `GET /me/portfolio` answers 404 (backend not deployed), the
  tab is hidden.
- Hire (`ui/ats`, pipeline card): "Their work" button on applications with
  `consent_at`, opening a dialog with the photo grid (tap to enlarge), past
  work and links (`rel="nofollow noopener noreferrer" target="_blank"`).
  Unimplemented/unavailable → a quiet "Not available yet" line, nothing
  breaks.

## Left out / follow-ups (owner)

- Matching text: placement rebuild is driven by CV text and chat drafts;
  adding portfolio text is not trivial or obviously safe (captions are
  free text). Follow-up.
- Admin UI for moderation, and an employer "report this photo" action.
- Account deletion does not exist yet in matching; when it lands it must
  delete portfolio rows and objects.
- Confirm after deploy that the files service serves matching's own private
  media back (see Storage); otherwise add the R2 variables to matching.
- WebP decoding is covered by the decoder library, not by a test fixture
  (Go cannot encode WebP; no fixture is checked in).
