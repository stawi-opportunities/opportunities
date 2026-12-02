import { BRAND } from "@design/brand";

/**
 * The product lockup (leaf logo + the accent word in green caps, from
 * ui/data/brand.json), mirroring layouts/partials/brand-lockup.html, with
 * this app's name beside it. Decorative: the link around it carries the name.
 */
export function Lockup({ product, size = "md" }: { product: string; size?: "sm" | "md" }) {
  const h = size === "sm" ? "h-6" : "h-7";
  const t = size === "sm" ? "text-[1.35rem]" : "text-[1.6rem]";
  return (
    <span className="inline-flex items-end gap-1.5 leading-none" aria-hidden="true">
      <img src={BRAND.logo} alt="" width={502} height={156} className={`${h} w-auto dark:hidden`} />
      <img src={BRAND.logoDark} alt="" width={623} height={190} className={`${h} hidden w-auto dark:block`} />
      <span className={`${t} -mb-[0.06em] font-extrabold tracking-tight text-brand-ink`}>{BRAND.wordmark[1]}</span>
      <span className="mb-[0.1em] ml-1.5 rounded-full bg-brand-soft px-2 py-0.5 text-xs font-semibold text-brand-ink">
        {product}
      </span>
    </span>
  );
}
