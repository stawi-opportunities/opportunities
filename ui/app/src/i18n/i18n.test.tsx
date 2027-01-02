import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import { act, fireEvent, render, screen } from '@testing-library/react';
import { renderToString } from 'react-dom/server';
import { DashboardNav } from '@/components/dashboard/DashboardNav';
import { I18nProvider, LANG_STORAGE_KEY, useI18n } from './I18nProvider';
import {
  CATALOG,
  DEFAULT_LANG,
  LANG_LABEL,
  SUPPORTED_LANGS,
  lookup,
  type LangCode,
  type StringKey,
} from './strings';

function Probe() {
  const { lang, setLang, t, dir, languages, labelFor } = useI18n();
  return (
    <div>
      <span data-testid="lang">{lang}</span>
      <span data-testid="dir">{dir}</span>
      <span data-testid="labels">{languages.map(labelFor).join(',')}</span>
      <span data-testid="settings">{t('nav.settings')}</span>
      <span data-testid="fallback">{t('portfolio.title')}</span>
      <button type="button" onClick={() => setLang('sw')}>
        to-sw
      </button>
      <button type="button" onClick={() => setLang('en')}>
        to-en
      </button>
    </div>
  );
}

beforeEach(() => {
  localStorage.clear();
  document.documentElement.lang = '';
});

afterEach(() => {
  localStorage.clear();
  document.documentElement.lang = '';
});

describe('Swahili UI string catalog', () => {
  it('registers English and Swahili with labels, keeping English as the default', () => {
    expect(SUPPORTED_LANGS).toEqual(['en', 'sw']);
    expect(DEFAULT_LANG).toBe('en');
    expect(LANG_LABEL).toEqual({ en: 'English', sw: 'Kiswahili' });
  });

  it('has a non-empty Swahili entry for every key it defines, and no unknown keys', () => {
    for (const [key, value] of Object.entries(CATALOG.sw)) {
      expect(CATALOG.en[key as StringKey], key).toBeTruthy();
      expect(value, key).toBeTruthy();
    }
  });

  it('looks up Swahili and falls back to English or the caller text', () => {
    expect(lookup('en', 'nav.settings')).toBe('Settings');
    expect(lookup('sw', 'nav.settings')).toBe('Mipangilio');
    expect(lookup('sw', 'dash.title')).toBe('Dashibodi yako');
    // Not in the first Swahili slice: English fallback.
    expect(lookup('sw', 'portfolio.title')).toBe(CATALOG.en['portfolio.title']);
    expect(lookup('sw', 'missing.key' as StringKey, 'Fallback')).toBe('Fallback');
    expect(lookup('sw', 'missing.key' as StringKey)).toBe('missing.key');
  });
});

describe('I18nProvider', () => {
  it('defaults to English and switches to Swahili, persisting the choice', () => {
    render(
      <I18nProvider>
        <Probe />
      </I18nProvider>
    );
    expect(screen.getByTestId('lang')).toHaveTextContent('en');
    expect(screen.getByTestId('settings')).toHaveTextContent('Settings');
    expect(screen.getByTestId('fallback')).toHaveTextContent('Show your work');
    expect(screen.getByTestId('labels')).toHaveTextContent('English,Kiswahili');
    expect(screen.getByTestId('dir')).toHaveTextContent('ltr');

    fireEvent.click(screen.getByRole('button', { name: 'to-sw' }));
    expect(screen.getByTestId('lang')).toHaveTextContent('sw');
    expect(screen.getByTestId('settings')).toHaveTextContent('Mipangilio');
    // Untranslated key keeps the English text in Swahili mode.
    expect(screen.getByTestId('fallback')).toHaveTextContent('Show your work');
    expect(localStorage.getItem(LANG_STORAGE_KEY)).toBe('sw');
    expect(document.documentElement.lang).toBe('sw');

    fireEvent.click(screen.getByRole('button', { name: 'to-en' }));
    expect(screen.getByTestId('lang')).toHaveTextContent('en');
    expect(screen.getByTestId('settings')).toHaveTextContent('Settings');
    expect(localStorage.getItem(LANG_STORAGE_KEY)).toBe('en');
    expect(document.documentElement.lang).toBe('en');
  });

  it('restores a saved language and ignores an unsupported stored value', () => {
    localStorage.setItem(LANG_STORAGE_KEY, 'sw');
    const first = render(
      <I18nProvider>
        <Probe />
      </I18nProvider>
    );
    expect(screen.getByTestId('lang')).toHaveTextContent('sw');
    expect(screen.getByTestId('settings')).toHaveTextContent('Mipangilio');
    first.unmount();

    localStorage.setItem(LANG_STORAGE_KEY, 'fr');
    render(
      <I18nProvider>
        <Probe />
      </I18nProvider>
    );
    expect(screen.getByTestId('lang')).toHaveTextContent('en');
    expect(screen.getByTestId('settings')).toHaveTextContent('Settings');
  });

  it('syncs all islands on the page when one switches language', () => {
    render(
      <>
        <I18nProvider>
          <Probe />
        </I18nProvider>
        <I18nProvider>
          <Probe />
        </I18nProvider>
      </>
    );
    fireEvent.click(screen.getAllByRole('button', { name: 'to-sw' })[0]!);
    expect(screen.getAllByTestId('lang').every((el) => el.textContent === 'sw')).toBe(true);
    expect(screen.getAllByTestId('settings').every((el) => el.textContent === 'Mipangilio')).toBe(
      true
    );
  });

  it('renders English on the server even when a browser preference is stored', () => {
    localStorage.setItem(LANG_STORAGE_KEY, 'sw');
    const html = renderToString(
      <I18nProvider initialLang="en">
        <Probe />
      </I18nProvider>
    );
    expect(html).toContain('Settings');
    expect(html).not.toContain('Mipangilio');
  });

  it('translates the dashboard navigation when Swahili is active', () => {
    localStorage.setItem(LANG_STORAGE_KEY, 'sw');
    render(
      <I18nProvider>
        <DashboardNav active="matches" onNavigate={() => undefined} orientation="vertical" />
      </I18nProvider>
    );
    expect(screen.getByRole('tab', { name: 'Orodha fupi' })).toHaveAttribute(
      'aria-selected',
      'true'
    );
    expect(screen.getByRole('tab', { name: 'Maombi' })).toBeInTheDocument();
    expect(screen.getByRole('tab', { name: 'Mipangilio' })).toBeInTheDocument();
  });

  it('rejects an unsupported code passed at runtime', () => {
    function BadSwitcher() {
      const { setLang, t } = useI18n();
      return (
        <button type="button" onClick={() => setLang('fr' as LangCode)}>
          {t('nav.settings')}
        </button>
      );
    }
    render(
      <I18nProvider>
        <BadSwitcher />
      </I18nProvider>
    );
    act(() => {
      fireEvent.click(screen.getByRole('button', { name: 'Settings' }));
    });
    expect(localStorage.getItem(LANG_STORAGE_KEY)).toBe('en');
    expect(screen.getByRole('button')).toHaveTextContent('Settings');
  });
});
