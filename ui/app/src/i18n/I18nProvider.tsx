import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useState,
  type ReactNode,
} from 'react';
import {
  DEFAULT_LANG,
  LANG_LABEL,
  RTL_LANGS,
  SUPPORTED_LANGS,
  lookup,
  type LangCode,
  type StringKey,
} from './strings';

/** Browser-persisted UI language choice, alongside the existing theme key. */
export const LANG_STORAGE_KEY = 'stawi-lang';
/** Fired when an island changes language so other islands on the page follow. */
export const LANG_EVENT = 'stawi-language-change';

interface I18nContextValue {
  lang: LangCode;
  setLang: (code: LangCode) => void;
  t: (key: StringKey, fallback?: string) => string;
  dir: 'ltr' | 'rtl';
  labelFor: (code: LangCode) => string;
  languages: readonly LangCode[];
}

export function isLangCode(value: unknown): value is LangCode {
  return typeof value === 'string' && (SUPPORTED_LANGS as string[]).includes(value);
}

function getStoredLang(): LangCode {
  try {
    if (typeof window === 'undefined') return DEFAULT_LANG;
    const stored = window.localStorage.getItem(LANG_STORAGE_KEY);
    return isLangCode(stored) ? stored : DEFAULT_LANG;
  } catch {
    return DEFAULT_LANG;
  }
}

function storeLang(lang: LangCode): void {
  try {
    if (typeof window !== 'undefined') window.localStorage.setItem(LANG_STORAGE_KEY, lang);
  } catch {
    /* storage unavailable (private mode, quota) */
  }
}

function applyDocumentLang(lang: LangCode): void {
  if (typeof document !== 'undefined') document.documentElement.lang = lang;
}

const value: I18nContextValue = {
  lang: DEFAULT_LANG,
  setLang: () => {},
  t: (key, fallback) => lookup(DEFAULT_LANG, key, fallback),
  dir: 'ltr',
  labelFor: (code) => LANG_LABEL[code] ?? code,
  languages: SUPPORTED_LANGS,
};

const I18nContext = createContext<I18nContextValue>(value);

export function I18nProvider({
  children,
  initialLang,
  hydrating = false,
}: {
  children: ReactNode;
  /** Fix the first render (SSR or tests); stored preferences are ignored. */
  initialLang?: LangCode;
  /** Hydrating server markup: start from the server's default, then sync. */
  hydrating?: boolean;
}) {
  const fixed = initialLang !== undefined;
  const [lang, setLangState] = useState<LangCode>(() => {
    if (initialLang !== undefined) return initialLang;
    if (hydrating) return DEFAULT_LANG;
    return getStoredLang();
  });

  // Read the saved preference after mount (hydration-safe when hydrating).
  useEffect(() => {
    if (fixed) return;
    const stored = getStoredLang();
    setLangState((cur) => (cur === stored ? cur : stored));
  }, [fixed]);

  useEffect(() => {
    applyDocumentLang(lang);
  }, [lang]);

  useEffect(() => {
    if (typeof window === 'undefined' || fixed) return;
    const sync = () => setLangState(getStoredLang());
    const onStorage = (e: StorageEvent) => {
      if (e.key !== null && e.key !== LANG_STORAGE_KEY) return;
      sync();
    };
    window.addEventListener('storage', onStorage);
    window.addEventListener(LANG_EVENT, sync);
    return () => {
      window.removeEventListener('storage', onStorage);
      window.removeEventListener(LANG_EVENT, sync);
    };
  }, [fixed]);

  const setLang = useCallback((code: LangCode) => {
    const next = isLangCode(code) ? code : DEFAULT_LANG;
    setLangState(next);
    storeLang(next);
    applyDocumentLang(next);
    if (typeof window !== 'undefined') {
      window.dispatchEvent(new CustomEvent<LangCode>(LANG_EVENT, { detail: next }));
    }
  }, []);

  const t = useCallback((key: StringKey, fallback?: string) => lookup(lang, key, fallback), [lang]);

  const ctx = useMemo<I18nContextValue>(
    () => ({
      lang,
      setLang,
      t,
      dir: RTL_LANGS.has(lang) ? 'rtl' : 'ltr',
      labelFor: (code) => LANG_LABEL[code] ?? code,
      languages: SUPPORTED_LANGS,
    }),
    [lang, setLang, t]
  );

  return <I18nContext.Provider value={ctx}>{children}</I18nContext.Provider>;
}

export function useI18n(): I18nContextValue {
  return useContext(I18nContext);
}
