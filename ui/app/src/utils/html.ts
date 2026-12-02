/**
 * Parse server-sanitised HTML via DOMParser and append the parsed body
 * children to a target element. Never assigns innerHTML and never
 * executes scripts — DOMParser with "text/html" produces inert nodes.
 *
 * Used for OpportunitySnapshot.description which is stored as sanitized
 * HTML (pkg/publish.DescriptionHTML / bluemonday UGC).
 */
export function mountSanitisedHTML(target: Element, html: string | undefined) {
  if (!html) return;
  const doc = new DOMParser().parseFromString(html, 'text/html');
  const frag = document.createDocumentFragment();
  for (const child of Array.from(doc.body.childNodes)) frag.appendChild(child);
  target.appendChild(frag);
}

/**
 * Many sources mark section titles as plain paragraphs ("Key
 * responsibilities:" followed by a list). Promote those to <h2> so the
 * description has a real outline for readers and screen readers. A
 * paragraph qualifies when it is short, has no sentence punctuation in the
 * middle, and is directly followed by a list.
 */
export function promoteSectionHeadings(root: Element): number {
  let n = 0;
  for (const p of Array.from(root.querySelectorAll(':scope > p'))) {
    const text = (p.textContent ?? '').trim();
    const next = p.nextElementSibling;
    if (!text || text.length > 70 || !next || !/^(UL|OL)$/.test(next.tagName)) continue;
    if (/[.!?]\s/.test(text) || /[.!?]$/.test(text)) continue;
    const h = root.ownerDocument.createElement('h2');
    h.textContent = text.replace(/\s*:\s*$/, '');
    p.replaceWith(h);
    n++;
  }
  return n;
}
