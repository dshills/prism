export interface Line {
  sku: string;
  qty: number;
  unitCents: number;
}

export interface Hold {
  id: string;
  sku: string;
  qty: number;
}

export interface Inventory {
  reserve(sku: string, qty: number, ref: string): Promise<Hold>;
  release(holdId: string): Promise<void>;
  commit(holdId: string): Promise<void>;
}

export interface Payments {
  charge(orderId: string, cents: number): Promise<{ chargeId: string }>;
}

export class OutOfStock extends Error {
  constructor(readonly sku: string) {
    super(`out of stock: ${sku}`);
  }
}

export type PlaceResult =
  | { status: "placed"; chargeId: string }
  | { status: "out_of_stock"; sku: string }
  | { status: "payment_failed"; reason: string };

// placeOrder holds stock for every line, charges the customer, and then
// commits the holds.
export async function placeOrder(
  inv: Inventory,
  pay: Payments,
  orderId: string,
  lines: Line[],
): Promise<PlaceResult> {
  const holds: Hold[] = [];
  try {
    for (const line of lines) {
      const hold = await inv.reserve(line.sku, line.qty, orderId);
      if (hold.qty < line.qty) {
        holds.push(hold);
        throw new OutOfStock(line.sku);
      }
      holds.push(hold);
    }
  } catch (err) {
    for (const h of holds) {
      await inv.release(h.id);
    }
    if (err instanceof OutOfStock) {
      return { status: "out_of_stock", sku: err.sku };
    }
    throw err;
  }

  const total = lines.reduce((sum, l) => sum + l.qty * l.unitCents, 0);
  let chargeId: string;
  try {
    ({ chargeId } = await pay.charge(orderId, total));
  } catch (err) {
    for (const h of holds) {
      await inv.release(h.id);
    }
    return { status: "payment_failed", reason: String(err) };
  }
  for (const h of holds) {
    await inv.commit(h.id);
  }
  return { status: "placed", chargeId };
}
