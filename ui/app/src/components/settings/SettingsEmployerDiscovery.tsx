import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  fetchEmployerDiscovery,
  updateEmployerDiscovery,
  type EmployerDiscovery,
} from '@/api/profile';
import { Panel } from '@/components/dashboard/Panel';
import { SwitchRow } from '@/components/ui/Switch';
import { useToast } from '@/hooks/useToast';

const QUERY_KEY = ['me', 'employer-discovery'] as const;

function sinceLabel(iso?: string): string {
  if (!iso) return '';
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return '';
  return d.toLocaleDateString('en-GB', { day: 'numeric', month: 'short', year: 'numeric' });
}

/**
 * The seeker's opt-in to being found by employers in Stawi CV Hire
 * (GET/PUT /me/employer-discovery). Off unless they turn it on; the copy
 * says exactly what the talent search shares (apps/matching talent.go).
 */
export function SettingsEmployerDiscovery() {
  const { push } = useToast();
  const qc = useQueryClient();
  const query = useQuery({
    queryKey: QUERY_KEY,
    queryFn: fetchEmployerDiscovery,
    staleTime: 60_000,
  });

  const mutation = useMutation({
    mutationFn: (on: boolean) => updateEmployerDiscovery(on),
    onSuccess: (data: EmployerDiscovery) => {
      qc.setQueryData(QUERY_KEY, data);
      push(
        data.discoverable ? 'Employers can now find you.' : 'Employers can no longer find you.',
        'success'
      );
    },
    onError: () => push('We could not save that. Please try again.', 'error'),
  });

  const on = !!query.data?.discoverable;
  const since = on ? sinceLabel(query.data?.since) : '';

  return (
    <Panel id="employer-discovery" title="Let employers find you">
      <p className="text-sm text-secondary">
        Employers who use Stawi CV Hire to fill a job can look for workers here. Turn this on to be
        one of the people they can find.
      </p>
      <div className="mt-4">
        <SwitchRow
          label="Employers can find me"
          hint="Off unless you turn it on. You can turn it off at any time."
          checked={on}
          disabled={!query.isSuccess || mutation.isPending}
          onChange={(next) => mutation.mutate(next)}
        />
        {since && <p className="mt-1 text-xs text-secondary">On since {since}</p>}
      </div>
      {query.isError && (
        <p role="alert" className="mt-3 text-sm text-danger-ink">
          We could not load this setting. Please refresh the page.
        </p>
      )}
      <h3 className="mt-5 text-sm font-medium text-main">When it is on</h3>
      <ul className="mt-2 list-disc space-y-1.5 pl-5 text-sm text-secondary">
        <li>Employers see your name and your job title.</li>
        <li>
          We use your job title, skills and the “about you” part of your profile to show you for
          jobs that fit you.
        </li>
        <li>
          An employer can add you to a job they are hiring for. We then send you their messages
          about it, such as an interview time.
        </li>
        <li>Employers never see your phone number or email.</li>
      </ul>
      <p className="mt-3 text-xs text-secondary">
        If you turn it off, employers can no longer find you or add you to a job. Jobs an employer
        already added you to stay with that employer.
      </p>
    </Panel>
  );
}
