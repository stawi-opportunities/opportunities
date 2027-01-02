import { useQuery } from '@tanstack/react-query';
import { fetchPublicHireStories, type PublicHireStory } from '@/api/hireStories';

function storySentence(story: PublicHireStory): string {
  let sentence = `${story.display_name} was hired`;
  if (story.job_title) sentence += ` as ${story.job_title}`;
  if (story.employer) sentence += ` at ${story.employer}`;
  return `${sentence}.`;
}

function formatDate(iso: string): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return '';
  return d.toLocaleDateString('en-GB', { day: 'numeric', month: 'short', year: 'numeric' });
}

/**
 * Public hire stories: only published stories whose seeker consent record is
 * still active are returned by the API. Nothing is cached and no story is
 * seeded or invented here; until a seeker gives written consent the list is
 * truthfully empty.
 */
export default function HireStoriesPage() {
  const query = useQuery({
    queryKey: ['public', 'hire-stories'],
    queryFn: fetchPublicHireStories,
    staleTime: 0,
    refetchOnWindowFocus: true,
  });
  const stories = query.data?.stories ?? [];

  return (
    <section aria-labelledby="hire-stories-list" className="mt-10">
      <h2 id="hire-stories-list" className="text-2xl">
        Published hire stories
      </h2>
      <p className="mt-2 max-w-2xl text-secondary">
        Every story here was shared by a seeker who was hired through Stawi Hire and gave written
        consent to publish it. Withdrawing consent removes the story from this page.
      </p>

      {query.isLoading && (
        <p role="status" className="mt-6 text-secondary">
          Loading hire stories…
        </p>
      )}
      {query.isError && (
        <div role="alert" className="callout-danger mt-6">
          <p>We could not load hire stories just now. Check your connection and try again.</p>
          <button type="button" className="btn-secondary mt-3" onClick={() => void query.refetch()}>
            Try again
          </button>
        </div>
      )}
      {query.isSuccess && stories.length === 0 && (
        <div role="status" className="mt-6 rounded-xl bg-surface-muted px-5 py-6">
          <p className="text-main">No hire stories have been published yet.</p>
          <p className="mt-1 text-sm text-secondary">
            A story appears here only after a seeker is hired through Stawi Hire and gives written
            consent to share the details they choose. We never write or publish a story without that
            consent record.
          </p>
        </div>
      )}
      {query.isSuccess && stories.length > 0 && (
        <ul className="mt-6 space-y-4">
          {stories.map((story, i) => (
            <li
              key={`${story.display_name}-${story.published_at}-${i}`}
              className="rounded-xl border border-muted bg-surface px-5 py-5"
            >
              <p className="text-lg text-main">{storySentence(story)}</p>
              <p className="mt-2 text-xs text-secondary">
                Shared with written consent
                {story.published_at ? ` · ${formatDate(story.published_at)}` : ''}
              </p>
            </li>
          ))}
        </ul>
      )}
    </section>
  );
}
