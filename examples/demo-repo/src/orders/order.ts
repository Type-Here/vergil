export interface LineItem {
  sku: string;
  price: number;
  qty: number;
}

export type Discount =
  | { kind: "percent"; value: number }
  | { kind: "amount"; value: number };

export interface Order {
  id: string;
  customerId: string;
  items: LineItem[];
  discount?: Discount;
  subtotal: number;
  total: number;
}

export function computeSubtotal(items: LineItem[]): number {
  return items.reduce((sum, item) => sum + item.price * item.qty, 0);
}

export function applyDiscount(subtotal: number, discount?: Discount): number {
  if (!discount) {
    return subtotal;
  }
  if (discount.value < 0) {
    throw new RangeError("Discount value must not be negative");
  }
  if (discount.kind === "percent" && discount.value > 100) {
    throw new RangeError("Percent discount must not exceed 100");
  }
  const reduction =
    discount.kind === "percent"
      ? (subtotal * discount.value) / 100
      : discount.value;
  return Math.max(0, subtotal - reduction);
}
