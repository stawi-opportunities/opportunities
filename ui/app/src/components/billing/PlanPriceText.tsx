import { useProductPrice, type PricedProduct } from '@/utils/localPrice';

/** The visitor's price for a product ("KES 1,429", "US$11"), from GET /billing/plans. */
export function PlanPriceText({ product }: { product: PricedProduct }) {
  return <>{useProductPrice(product).display}</>;
}
