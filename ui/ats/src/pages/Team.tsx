import { useState, type FormEvent } from "react";
import { api, type Invite, type Member, type Role } from "../api";
import { currentProfileId } from "../auth";
import { errorText } from "../format";
import { useAsync } from "../useAsync";
import { ConfirmDialog } from "../components/Dialog";
import { ErrorState, SkeletonList, useToast } from "../components/ui";
import { useWorkspace } from "../workspace";

export const ROLE_LABEL: Record<Role, string> = {
  owner: "Owner",
  recruiter: "Recruiter",
  interviewer: "Interviewer",
};

const ROLE_HELP: Record<Role, string> = {
  owner: "Everything, including members and invites.",
  recruiter: "Posts jobs, moves candidates, books interviews and hires.",
  interviewer: "Sees jobs and candidates, books and runs interviews.",
};

/** Roles a member can be given; an invite never makes an owner. */
const ROLES: Role[] = ["recruiter", "interviewer", "owner"];
const INVITE_ROLES: Role[] = ["recruiter", "interviewer"];

/** Members & invites of the current workspace. Owners manage; others see the team. */
export function Team() {
  const { state } = useWorkspace();
  const isOwner = state.status === "ready" && state.current?.role === "owner";
  const members = useAsync(() => api.listMembers(), []);
  const invites = useAsync(() => (isOwner ? api.listInvites() : Promise.resolve([] as Invite[])), [isOwner]);
  const me = useAsync(() => currentProfileId(), []);
  const [removing, setRemoving] = useState<Member | null>(null);
  // Members carry only a profile id: name them by the invite they accepted.
  const label = (m: Member | null) => {
    if (!m) return "";
    if (m.profile_id === me.data) return "You";
    return invites.data?.find((i) => i.accepted_by === m.profile_id)?.email ?? "Teammate";
  };
  const [busy, setBusy] = useState("");
  const toast = useToast();

  const run = async (key: string, fn: () => Promise<unknown>, done: string) => {
    setBusy(key);
    try {
      await fn();
      await Promise.all([members.reload(), invites.reload()]);
      toast(done);
    } catch (e) {
      toast(errorText(e), "error");
    } finally {
      setBusy("");
    }
  };

  return (
    <section className="panel mt-6" aria-labelledby="team-h">
      <h2 id="team-h" className="text-xl">
        Members &amp; invites
      </h2>
      <p className="mt-1 text-secondary">Everyone here can see this workspace&rsquo;s jobs and candidates.</p>

      {members.error && <ErrorState message={members.error} onRetry={() => void members.reload()} />}
      {members.loading && !members.data && <SkeletonList rows={2} label="Loading members" />}
      {members.data && (
        <ul className="mt-4 list-rows" aria-label="Members">
          {members.data.map((m) => (
            <li key={m.profile_id} className="flex flex-wrap items-center justify-between gap-3 py-3">
              <span className="font-semibold">{label(m)}</span>
              {isOwner && m.profile_id !== me.data ? (
                <span className="flex items-center gap-2">
                  <label className="sr-only" htmlFor={`role-${m.profile_id}`}>
                    Role of {label(m)}
                  </label>
                  <select
                    id={`role-${m.profile_id}`}
                    className="input-field py-2 text-sm"
                    value={m.role}
                    disabled={busy !== ""}
                    onChange={(e) =>
                      void run(m.profile_id, () => api.changeMemberRole(m.profile_id, e.target.value as Role), "Role changed.")
                    }
                  >
                    {ROLES.map((r) => (
                      <option key={r} value={r}>
                        {ROLE_LABEL[r]}
                      </option>
                    ))}
                  </select>
                  <button type="button" className="btn-ghost btn-sm" onClick={() => setRemoving(m)} disabled={busy !== ""}>
                    Remove
                  </button>
                </span>
              ) : (
                <span className="text-secondary">{ROLE_LABEL[m.role]}</span>
              )}
            </li>
          ))}
        </ul>
      )}

      {isOwner && <InviteForm onInvited={() => void invites.reload()} />}

      {isOwner && invites.data && invites.data.length > 0 && (
        <>
          <h3 className="mt-6 text-lg">Invites</h3>
          <ul className="mt-2 list-rows" aria-label="Invites">
            {invites.data.map((inv) => (
              <li key={inv.id} className="flex flex-wrap items-center justify-between gap-3 py-3">
                <span>
                  <span className="font-semibold">{inv.email}</span>
                  <span className="text-secondary"> · {ROLE_LABEL[inv.role]} · {inv.status}</span>
                </span>
                {inv.status === "pending" && (
                  <button
                    type="button"
                    className="btn-ghost btn-sm"
                    disabled={busy !== ""}
                    onClick={() => void run(inv.id, () => api.revokeInvite(inv.id), `Invite to ${inv.email} revoked.`)}
                  >
                    Revoke
                  </button>
                )}
              </li>
            ))}
          </ul>
        </>
      )}

      <ConfirmDialog
        open={removing !== null}
        title="Remove from the workspace?"
        message={`${label(removing)} loses access to this workspace at once.`}
        confirmLabel="Remove"
        danger
        busy={busy !== ""}
        onCancel={() => setRemoving(null)}
        onConfirm={() => {
          const m = removing;
          setRemoving(null);
          if (m) void run(m.profile_id, () => api.removeMember(m.profile_id), "Member removed.");
        }}
      />
    </section>
  );
}

function InviteForm({ onInvited }: { onInvited: () => void }) {
  const [email, setEmail] = useState("");
  const [role, setRole] = useState<Role>("recruiter");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [link, setLink] = useState("");
  const [invitedEmail, setInvitedEmail] = useState("");
  const toast = useToast();

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (!/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(email.trim())) {
      setError("Enter a valid email address.");
      return;
    }
    setBusy(true);
    setError("");
    setLink("");
    try {
      const r = await api.inviteMember(email.trim(), role);
      setLink(r.url);
      setInvitedEmail(r.invite.email);
      setEmail("");
      toast(`Invite sent to ${r.invite.email}.`);
      onInvited();
    } catch (err) {
      setError(errorText(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <form className="mt-6" onSubmit={(e) => void submit(e)} noValidate aria-labelledby="invite-h">
      <h3 id="invite-h" className="text-lg">
        Invite a teammate
      </h3>
      <div className="mt-3 grid gap-3 sm:grid-cols-[1fr_12rem]">
        <div>
          <label htmlFor="inv-email" className="field-label">
            Email
          </label>
          <input
            id="inv-email"
            type="email"
            className="input-field"
            value={email}
            autoComplete="off"
            onChange={(e) => setEmail(e.target.value)}
            aria-invalid={error ? true : undefined}
          />
        </div>
        <div>
          <label htmlFor="inv-role" className="field-label">
            Role
          </label>
          <select id="inv-role" className="input-field" value={role} onChange={(e) => setRole(e.target.value as Role)}>
            {INVITE_ROLES.map((r) => (
              <option key={r} value={r}>
                {ROLE_LABEL[r]}
              </option>
            ))}
          </select>
        </div>
      </div>
      <p className="field-hint">{ROLE_HELP[role]}</p>
      {error && (
        <p role="alert" className="field-error">
          {error}
        </p>
      )}
      <button type="submit" className="btn-primary mt-4" disabled={busy} aria-busy={busy || undefined}>
        {busy ? "Sending…" : "Send invite"}
      </button>
      {link && (
        <div className="well mt-4">
          <p className="font-semibold">
            We emailed the invite. Only {invitedEmail || "the invited person"}, signed in with that verified email address, can
            accept it (once, within 7 days). You can also send them this link:
          </p>
          {/* Text, not a link: opening it here would accept as the owner. */}
          <p className="mt-2 break-all rounded-lg bg-surface px-3 py-2 font-mono text-sm" aria-label="Invite link">
            {link}
          </p>
          <button
            type="button"
            className="btn-secondary btn-sm mt-3"
            onClick={() =>
              void navigator.clipboard
                ?.writeText(link)
                .then(() => toast("Link copied."))
                .catch(() => toast("Copy the link by hand.", "error"))
            }
          >
            Copy link
          </button>
        </div>
      )}
    </form>
  );
}
