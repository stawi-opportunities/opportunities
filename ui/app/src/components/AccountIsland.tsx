import { StawiAuth } from './StawiAuth';
import { usePostingEnabled } from '@/postjob/probe';

/** Header account control (Sign in / avatar). The rest of the header is Hugo HTML. */
export default function AccountIsland() {
  return (
    <>
      <StawiAuth />
      <PostingProbe />
    </>
  );
}

/**
 * Every page has the header, so the header asks (once per session) whether
 * posting a job is available, and reveals the "Post a job" links if so.
 */
function PostingProbe() {
  usePostingEnabled();
  return null;
}
