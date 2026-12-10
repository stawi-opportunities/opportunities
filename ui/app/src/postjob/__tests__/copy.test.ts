import { describe, expect, it } from 'vitest';
import { postCopy } from '../copy';

// The review copy promises only what the system does: a moderator reviews
// a held post, and the poster is messaged when it is released or rejected
// (no promised turnaround time).
describe('post review copy', () => {
  it.each(['form.review', 'done.reviewLead'] as const)(
    '%s states the review and the message, not a speed',
    (key) => {
      const text = postCopy(key);
      expect(text).toMatch(/moderator/);
      expect(text).toMatch(/message you when it is live/);
      expect(text).not.toMatch(/quick|soon|minutes|hours/i);
    }
  );
});
