import { useCallback, useEffect, useState, type FormEvent } from "react";
import { api, isPersonal, type CompanyProfile as CompanyProfileData, type CompanyProfileInput } from "../api";
import { useWorkspace } from "../workspace";
import { ErrorState, useToast } from "./ui";
import { errorText } from "../format";

const EMPTY: CompanyProfileInput = {
  name: "",
  logo_url: "",
  description: "",
  website: "",
  industry: "",
  country: "",
  city: "",
};

function inputOf(p: CompanyProfileData): CompanyProfileInput {
  return {
    name: p.name,
    logo_url: p.logo_url,
    description: p.description,
    website: p.website,
    industry: p.industry,
    country: p.country,
    city: p.city,
  };
}

/** The workspace's verification state, as the employer sees it. */
function VerificationStatus({ profile }: { profile: CompanyProfileData | null }) {
  if (!profile) return null;
  const verified = profile.verified && profile.verification_status === "verified";
  const revoked = profile.verification_status === "revoked";
  return (
    <div className="mt-4 rounded-xl border border-muted bg-surface-muted p-4" data-testid="employer-verification">
      {verified ? (
        <div className="flex flex-wrap items-center gap-2">
          <span className="tag-brand" data-testid="verified-employer-badge">
            <span aria-hidden="true">✓</span>Verified employer
          </span>
          <span className="text-sm text-secondary">Applicants see this badge on the jobs you list.</span>
        </div>
      ) : revoked ? (
        <div data-testid="verification-revoked">
          <p className="font-semibold text-main">Verification revoked</p>
          <p className="mt-1 text-sm text-secondary">
            The verified badge is not shown on your jobs. Saving your company profile does not restore it while a
            revocation is in place.
          </p>
        </div>
      ) : (
        <div data-testid="verification-unverified">
          <p className="font-semibold text-main">Not verified yet</p>
          <p className="mt-1 text-sm text-secondary">
            To earn the verified badge, keep a verified sign-in email or phone, save a real company name and website,
            post at least one job, and keep your listings free of moderation removals and confirmed scam reports.
          </p>
        </div>
      )}
    </div>
  );
}

/** The company workspace's public brand: logo, description, website and place. */
export function CompanyProfilePanel() {
  const { state, reload } = useWorkspace();
  const toast = useToast();
  const current = state.status === "ready" ? state.current : null;
  const personal = isPersonal(current);
  const canEdit = current?.role === "owner" || current?.role === "recruiter";
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState("");
  const [profile, setProfile] = useState<CompanyProfileData | null>(null);
  const [form, setForm] = useState<CompanyProfileInput>(EMPTY);
  const [busy, setBusy] = useState(false);
  const [uploading, setUploading] = useState(false);
  const [error, setError] = useState("");
  const [logoFailed, setLogoFailed] = useState(false);

  const load = useCallback(async () => {
    if (!current || isPersonal(current)) {
      setLoading(false);
      return;
    }
    setLoading(true);
    setLoadError("");
    try {
      const got = await api.getCompanyProfile();
      setProfile(got);
      setForm(inputOf(got));
      setLogoFailed(false);
    } catch (e) {
      setLoadError(errorText(e));
    } finally {
      setLoading(false);
    }
  }, [current]);

  useEffect(() => {
    void load();
  }, [load]);

  if (!current || personal) return null;

  const set = (key: keyof CompanyProfileInput) => (e: { target: { value: string } }) => {
    setForm((f) => ({ ...f, [key]: e.target.value }));
    setError("");
    if (key === "logo_url") setLogoFailed(false);
  };

  const uploadFile = async (file: File) => {
    setError("");
    if (!["image/png", "image/jpeg", "image/webp"].includes(file.type)) {
      setError("Choose a PNG, JPG or WebP logo file.");
      return;
    }
    if (file.size > 512 * 1024) {
      setError("Logo files must be 512 KB or smaller.");
      return;
    }
    setUploading(true);
    try {
      const bytes = new Uint8Array(await file.arrayBuffer());
      const saved = await api.uploadCompanyLogo(file.name, file.type, bytes);
      setProfile(saved);
      setForm((f) => ({ ...f, logo_url: saved.logo_url }));
      setLogoFailed(false);
      toast("Logo uploaded. Your listed jobs will show it.");
    } catch (err) {
      setError(errorText(err));
    } finally {
      setUploading(false);
    }
  };

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (!form.name.trim()) {
      setError("Enter the company name applicants see on jobs.");
      return;
    }
    setBusy(true);
    setError("");
    try {
      const saved = await api.updateCompanyProfile({
        ...form,
        name: form.name.trim(),
        logo_url: form.logo_url.trim(),
        website: form.website.trim(),
        industry: form.industry.trim(),
        country: form.country.trim().toUpperCase(),
        city: form.city.trim(),
        description: form.description.trim(),
      });
      setProfile(saved);
      setForm(inputOf(saved));
      toast("Company profile saved. Your listed jobs now show it.");
      if (current && saved.name !== current.name) {
        await reload(current.id);
      }
    } catch (err) {
      setError(errorText(err));
    } finally {
      setBusy(false);
    }
  };

  const logo = form.logo_url.trim();
  const previewLogo = /^https:\/\//.test(logo) && !logoFailed;

  return (
    <section className="panel" aria-labelledby="company-profile-h">
      <h2 id="company-profile-h" className="text-xl">
        Company profile
      </h2>
      <p className="mt-1 text-secondary">
        Applicants see this brand beside your jobs and on every job page you list.
      </p>
      <VerificationStatus profile={profile} />
      {loading && !profile ? (
        <div className="mt-5 flex flex-col gap-3" aria-busy="true" aria-label="Loading company profile">
          <span className="skeleton h-10 w-full" />
          <span className="skeleton h-10 w-full" />
          <span className="skeleton h-24 w-full" />
        </div>
      ) : loadError ? (
        <div className="mt-5">
          <ErrorState message={loadError} onRetry={() => void load()} />
        </div>
      ) : (
        <form className="mt-5 flex flex-col gap-4" onSubmit={(e) => void submit(e)} noValidate>
          {!canEdit && (
            <p className="rounded-xl bg-surface-muted px-4 py-3 text-sm text-secondary">
              Only workspace owners and recruiters can change the company profile.
            </p>
          )}
          <div className="grid gap-4 sm:grid-cols-2">
            <div>
              <label htmlFor="company-name" className="field-label">
                Company name
              </label>
              <input
                id="company-name"
                className="input-field"
                value={form.name}
                maxLength={100}
                disabled={!canEdit}
                autoComplete="organization"
                onChange={set("name")}
              />
              <p className="field-hint">Changing it renames the workspace and refreshes listed jobs.</p>
            </div>
            <div>
              <label htmlFor="company-website" className="field-label">
                Website
              </label>
              <input
                id="company-website"
                className="input-field"
                value={form.website}
                maxLength={300}
                type="url"
                disabled={!canEdit}
                placeholder="https://example.com"
                onChange={set("website")}
              />
            </div>
          </div>

          <div className="grid gap-4 sm:grid-cols-[auto_minmax(0,1fr)] sm:items-end">
            <div className="flex items-center gap-3">
              <div className="flex h-16 w-16 shrink-0 items-center justify-center overflow-hidden rounded-leaf-sm border border-muted bg-surface-muted text-xl font-bold text-brand-ink" aria-hidden="true">
                {previewLogo ? (
                  <img
                    src={logo}
                    alt=""
                    className="h-full w-full object-contain"
                    onError={() => setLogoFailed(true)}
                  />
                ) : (
                  (form.name.trim()[0] ?? "?").toUpperCase()
                )}
              </div>
            </div>
            <div>
              <label htmlFor="company-logo-file" className="field-label">
                Upload logo file
              </label>
              <input
                id="company-logo-file"
                type="file"
                accept="image/png,image/jpeg,image/webp"
                disabled={!canEdit || uploading}
                className="block w-full text-sm text-secondary file:mr-3 file:rounded-full file:border-0 file:bg-brand-soft file:px-4 file:py-2 file:text-sm file:font-semibold file:text-brand-ink hover:file:bg-brand-soft/80 disabled:cursor-not-allowed disabled:opacity-60"
                onChange={(e) => {
                  const file = e.target.files?.[0];
                  e.target.value = "";
                  if (file) void uploadFile(file);
                }}
              />
              <p className="field-hint">
                PNG, JPG or WebP, up to 512 KB. {uploading ? "Uploading…" : "Stored publicly for your job pages."}
              </p>
            </div>
          </div>

          <div>
            <label htmlFor="company-logo" className="field-label">
              Logo URL
            </label>
            <input
              id="company-logo"
              className="input-field"
              value={form.logo_url}
              maxLength={500}
              type="url"
              disabled={!canEdit || uploading}
              placeholder="https://example.com/logo.png"
              onChange={set("logo_url")}
            />
            <p className="field-hint">
              Or paste an image URL — we’ll fetch it, check it and store it for you.
            </p>
          </div>

          <div className="grid gap-4 sm:grid-cols-3">
            <div>
              <label htmlFor="company-industry" className="field-label">
                Industry
              </label>
              <input
                id="company-industry"
                className="input-field"
                value={form.industry}
                maxLength={100}
                disabled={!canEdit}
                placeholder="For example: Dairy"
                onChange={set("industry")}
              />
            </div>
            <div>
              <label htmlFor="company-city" className="field-label">
                City
              </label>
              <input
                id="company-city"
                className="input-field"
                value={form.city}
                maxLength={100}
                disabled={!canEdit}
                placeholder="Nakuru"
                onChange={set("city")}
              />
            </div>
            <div>
              <label htmlFor="company-country" className="field-label">
                Country code
              </label>
              <input
                id="company-country"
                className="input-field uppercase"
                value={form.country}
                maxLength={2}
                disabled={!canEdit}
                placeholder="KE"
                autoComplete="country"
                onChange={set("country")}
              />
              <p className="field-hint">Two letters, e.g. KE or TZ.</p>
            </div>
          </div>

          <div>
            <label htmlFor="company-description" className="field-label">
              About the company
            </label>
            <textarea
              id="company-description"
              className="input-field min-h-[7rem]"
              value={form.description}
              maxLength={2000}
              disabled={!canEdit}
              placeholder="What the company does and why an applicant should recognise the brand."
              onChange={set("description")}
            />
            <p className="field-hint">Plain text shown on every job page you list.</p>
          </div>

          {error && (
            <p role="alert" className="field-error">
              {error}
            </p>
          )}
          {canEdit && (
            <div>
              <button type="submit" className="btn-primary" disabled={busy || uploading || loading} aria-busy={busy || undefined}>
                {busy ? "Saving…" : "Save company profile"}
              </button>
            </div>
          )}
        </form>
      )}
    </section>
  );
}
