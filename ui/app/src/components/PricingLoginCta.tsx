import { useEffect, useState } from 'react';
import { useAuth } from '@/providers/AuthProvider';
import { startLoginReturningTo } from '@/auth/startLogin';

/**
 * Pricing plan buttons: start OIDC with returnTo = the plan URL so the user
 * lands on /onboarding/?plan=… after sign-in. The pricing page URL is left
 * alone (it used to be rewritten to /onboarding/?plan=… while still on
 * /pricing/); sign-in failures are shown instead of dropped.
 */
export default function PricingLoginCta() {
  const { hasSession, login } = useAuth();
  const [error, setError] = useState('');

  useEffect(() => {
    if (hasSession) return;
    const links = document.querySelectorAll<HTMLAnchorElement>('a[data-login-cta]');
    if (!links.length) return;

    const handlers: Array<{ el: HTMLAnchorElement; fn: (e: MouseEvent) => void }> = [];

    links.forEach((el) => {
      const fn = (e: MouseEvent) => {
        e.preventDefault();
        const href = el.getAttribute('href') || '/onboarding/';
        setError('');
        void startLoginReturningTo(login, href).then((res) => {
          if (!res.ok && res.message) setError(res.message);
        });
      };
      el.addEventListener('click', fn);
      handlers.push({ el, fn });
    });

    return () => {
      handlers.forEach(({ el, fn }) => el.removeEventListener('click', fn));
    };
  }, [hasSession, login]);

  if (!error) return null;
  return (
    <p
      className="mx-auto mt-4 max-w-md text-center text-sm text-red-700 dark:text-red-300"
      role="alert"
    >
      {error}
    </p>
  );
}
