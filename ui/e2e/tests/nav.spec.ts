import { expect, test } from '@playwright/test';
import { mockBackends } from '../support/mock';

const LINKS = [
  ['Jobs', '/jobs/'],
  ['Search', '/search/'],
  ['Pricing', '/pricing/'],
  ['FAQ', '/faq/'],
] as const;

test.describe('public nav', () => {
  test('desktop: primary links in the header, current section marked', async ({ page, viewport }) => {
    test.skip((viewport?.width ?? 0) < 768, 'desktop only');
    await mockBackends(page);
    await page.goto('/pricing/');
    const nav = page.getByRole('banner').getByRole('navigation', { name: 'Main' });
    for (const [name, href] of LINKS) {
      await expect(nav.getByRole('link', { name, exact: true })).toHaveAttribute('href', href);
    }
    await expect(nav.getByRole('link', { name: 'Pricing' })).toHaveAttribute('aria-current', 'page');
    await expect(nav.getByRole('link', { name: 'Jobs' })).not.toHaveAttribute('aria-current', /.*/);
    await expect(page.getByRole('button', { name: 'Menu' })).toBeHidden();
  });

  test('the pre-hydration header already has the links (no JS)', async ({ browser }) => {
    const ctx = await browser.newContext({ javaScriptEnabled: false });
    const page = await ctx.newPage();
    await page.goto('/jobs/');
    const hrefs = await page
      .locator('header nav[aria-label="Main"] a')
      .evaluateAll((as) => as.map((a) => a.getAttribute('href')));
    expect(hrefs).toEqual(LINKS.map(([, h]) => h));
    await ctx.close();
  });

  test('phone: menu button opens the links, Escape closes and returns focus', async ({
    page,
    viewport,
  }) => {
    test.skip((viewport?.width ?? 0) >= 768, 'phone only');
    await mockBackends(page);
    await page.goto('/jobs/');
    const button = page.getByRole('button', { name: 'Menu' });
    await expect(button).toHaveAttribute('aria-expanded', 'false');
    await expect(page.locator('#mobile-nav')).toHaveCount(0);

    const before = await page.evaluate(() => document.querySelector('main')?.getBoundingClientRect().top);
    await button.click();
    const panel = page.locator('#mobile-nav');
    await expect(panel).toBeVisible();
    await expect(page.getByRole('button', { name: 'Close menu' })).toHaveAttribute(
      'aria-expanded',
      'true'
    );
    for (const [name, href] of LINKS) {
      await expect(panel.getByRole('link', { name, exact: true })).toHaveAttribute('href', href);
    }
    // The panel floats over the page; content does not jump.
    const after = await page.evaluate(() => document.querySelector('main')?.getBoundingClientRect().top);
    expect(after).toBe(before);

    await page.keyboard.press('Escape');
    await expect(panel).toHaveCount(0);
    await expect(page.getByRole('button', { name: 'Menu' })).toBeFocused();

    await page.getByRole('button', { name: 'Menu' }).click();
    await panel.getByRole('link', { name: 'Pricing' }).click();
    await expect(page).toHaveURL(/\/pricing\/$/);
  });
});
