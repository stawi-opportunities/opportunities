import { describe, expect, it } from 'vitest';
import { embedAPIBase, embedAccent, embedFrameSnippet, embedScriptSnippet } from '../../ats/src/embed';

describe('job embed snippets', () => {
  it('points the script and the iframe at the public API and the company id', () => {
    expect(embedAPIBase()).toBe('https://api.stawi.org/opportunities');
    const id = 'dc6h9ujfukkqbc4s8a2g';
    const script = embedScriptSnippet(id, '#0F8534');
    expect(script).toContain('src="https://api.stawi.org/opportunities/embed/jobs.js"');
    expect(script).toContain(`data-company="${id}"`);
    expect(script).toContain('data-container="stawi-jobs"');
    expect(script).toContain('data-accent="#0f8534"');
    expect(script).toContain('<div id="stawi-jobs"></div>');

    const frame = embedFrameSnippet(id, '#0F8534');
    expect(frame).toContain(`src="https://api.stawi.org/opportunities/embed/companies/${id}?accent=%230f8534"`);
    expect(frame).toContain('title="Open roles"');
    expect(frame).toContain('width:100%');
  });

  it('drops an accent that is not a hex colour', () => {
    expect(embedAccent('red;background:url(https://evil.test)')).toBe('#0f8534');
    expect(embedScriptSnippet('acme', 'red')).toContain('data-accent="#0f8534"');
    expect(embedScriptSnippet('a"b<c', '#0f8534')).toContain('data-company="a&quot;b&lt;c"');
  });
});
