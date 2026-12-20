import { Order, applyDiscount, computeSubtotal } from "./order";
import { OrderRepository } from "./repository";

export class OrderService {
  constructor(private repo: OrderRepository) {}

  async checkout(order: Order): Promise<Order> {
    const subtotal = computeSubtotal(order.items);
    const total = applyDiscount(subtotal, order.discount);
    const priced = { ...order, subtotal, total };
    await this.repo.save(priced);
    return priced;
  }
}
