import { describe, expect, it } from 'vitest';
import { mountSanitisedHTML, promoteSectionHeadings } from './html';

function mount(html: string) {
  const el = document.createElement('div');
  mountSanitisedHTML(el, html);
  promoteSectionHeadings(el);
  return el;
}

describe('promoteSectionHeadings', () => {
  it('turns a short label before a list into a heading and drops the colon', () => {
    const el = mount('<p>Key responsibilities:</p><ul><li>Ship</li></ul>');
    expect(el.querySelector('h2')?.textContent).toBe('Key responsibilities');
    expect(el.querySelector('p')).toBeNull();
  });

  it('leaves sentences and paragraphs not followed by a list alone', () => {
    const el = mount(
      '<p>We are hiring. You will lead the team.</p><ul><li>x</li></ul><p>Benefits</p><p>Good pay.</p>'
    );
    expect(el.querySelectorAll('h2')).toHaveLength(0);
    expect(el.querySelectorAll('p')).toHaveLength(3);
  });

  it('only looks at top-level paragraphs', () => {
    const el = mount('<div><p>Nested</p><ul><li>x</li></ul></div>');
    expect(el.querySelector('h2')).toBeNull();
  });
});
