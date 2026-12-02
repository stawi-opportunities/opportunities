import { expect, test } from '@playwright/test';
import { mockBackends } from '../support/mock';

// The header (and the pages) fit small phones: nothing scrolls sideways and
// the menu button is fully on screen, from 320 px up.
test.skip(({ viewport }) => (viewport?.width ?? 0) >= 768, 'phone widths only');

for (const width of [320, 360]) {
  for (const path of ['/', '/jobs/', '/pricing/', '/no-such-page/']) {
    test(`${width}px ${path}: no sideways scroll, menu button on screen`, async ({ page }) => {
      await page.setViewportSize({ width, height: 740 });
      await mockBackends(page);
      await page.goto(path);
      // The account control mounts late; measure once it has rendered.
      await expect(page.locator('#mount-account').getByRole('button').first()).toBeVisible();
      expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width);
      const menu = await page.getByRole('button', { name: 'Menu' }).boundingBox();
      expect(menu).not.toBeNull();
      expect(menu!.x).toBeGreaterThanOrEqual(0);
      expect(menu!.x + menu!.width).toBeLessThanOrEqual(width);
    });
  }
}
