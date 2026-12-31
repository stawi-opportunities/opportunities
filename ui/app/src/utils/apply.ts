import { createExternalApplication } from '@/api/applications';
import { safeExternalUrl } from '@/utils/listing';

/** The hostname of an external apply link, used as the job source label. */
function sourceFromURL(url: string): string {
  try {
    return new URL(url).hostname.replace(/^www\./, '');
  } catch {
    return '';
  }
}

/**
 * Open the employer apply URL, then save the job in the candidate's Stawi CV
 * tracker as opened (not yet confirmed submitted). Never claims submission
 * until the candidate confirms it in the tracker.
 */
export async function openApplyAndTrack(
  opportunityId: string,
  applyURL: string | undefined | null,
  opts?: {
    title?: string;
    employer?: string;
    jobSource?: string;
    onTracked?: () => void;
    onTrackFailed?: () => void;
    toast?: (msg: string, kind: 'success' | 'error' | 'info') => void;
  }
): Promise<'opened' | 'no_url'> {
  const url = safeExternalUrl(applyURL);
  if (!url) {
    opts?.toast?.('No apply link for this role yet — open the job detail page.', 'info');
    return 'no_url';
  }
  window.open(url, '_blank', 'noopener,noreferrer');
  try {
    await createExternalApplication({
      opportunity_id: opportunityId,
      job_title: opts?.title?.trim() || 'External job',
      employer: opts?.employer?.trim() || '',
      job_url: url,
      job_source: opts?.jobSource?.trim() || sourceFromURL(url),
      confirmed: false,
    });
    opts?.onTracked?.();
    opts?.toast?.(
      'Opened apply page — saved as opened in your applications. Confirm once you have submitted it.',
      'success'
    );
  } catch {
    opts?.onTrackFailed?.();
    opts?.toast?.(
      'Opened apply page, but we could not save it to your applications. You can add it manually in Applications.',
      'info'
    );
  }
  return 'opened';
}
