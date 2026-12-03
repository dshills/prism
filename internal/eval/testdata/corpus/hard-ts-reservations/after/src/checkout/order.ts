import { Hold, Inventory } from "./inventory";
import { Line, OutOfStock, mergeLines, reserveAll } from "./reserve";

export interface Payments {
  charge(orderId: string, cents: number): Promise<{ chargeId: string }>;
}

export interface Logger {
  error(msg: string, fields: Record<string, unknown>): void;
}

export interface Deps {
  inv: Inventory;
  pay: Payments;
  log: Logger;
}

export type PlaceResult =
  | { status: "placed"; chargeId: string }
  | { status: "out_of_stock"; sku: string; available: number }
  | { status: "payment_failed"; reason: string };

// placeOrder holds stock for every line, charges the customer, and then
// commits the holds.
export async function placeOrder(deps: Deps, orderId: string, lines: Line[]): Promise<PlaceResult> {
  if (lines.length === 0) {
    throw new Error(`order ${orderId} has no lines`);
  }
  const merged = mergeLines(lines);

  let holds: Hold[];
  try {
    holds = await reserveAll(deps.inv, orderId, merged);
  } catch (err) {
    if (err instanceof OutOfStock) {
      return { status: "out_of_stock", sku: err.sku, available: err.available };
    }
    throw err;
  }

  const total = merged.reduce((sum, l) => sum + l.qty * l.unitCents, 0);
  let chargeId: string;
  try {
    ({ chargeId } = await deps.pay.charge(orderId, total));
  } catch (err) {
    await releaseAll(deps, holds);
    return { status: "payment_failed", reason: err instanceof Error ? err.message : String(err) };
  }

  const committed = await Promise.allSettled(holds.map((h) => deps.inv.commit(h.id)));
  committed.forEach((r, i) => {
    if (r.status === "rejected") {
      // The customer has paid; the reconciler commits the holds of paid
      // orders, so this one is only logged.
      deps.log.error("commit hold failed", { order: orderId, hold: holds[i].id, err: String(r.reason) });
    }
  });
  return { status: "placed", chargeId };
}

// releaseAll gives back every hold. A release that fails is logged for the
// reconciler and does not stop the others.
async function releaseAll(deps: Deps, holds: Hold[]): Promise<void> {
  const results = await Promise.allSettled(holds.map((h) => deps.inv.release(h.id)));
  results.forEach((r, i) => {
    if (r.status === "rejected") {
      deps.log.error("release hold failed", { hold: holds[i].id, err: String(r.reason) });
    }
  });
}
