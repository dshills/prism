import { Hold, Inventory, StockLevel } from "./inventory";

export interface Line {
  sku: string;
  qty: number;
  unitCents: number;
}

export class OutOfStock extends Error {
  constructor(
    readonly sku: string,
    readonly wanted: number,
    readonly available: number,
  ) {
    super(`out of stock: ${sku} (wanted ${wanted}, available ${available})`);
  }
}

// mergeLines combines lines for the same SKU, so each SKU is reserved once.
export function mergeLines(lines: Line[]): Line[] {
  const bySku = new Map<string, Line>();
  for (const l of lines) {
    if (!Number.isInteger(l.qty) || l.qty <= 0) {
      throw new RangeError(`bad quantity ${l.qty} for ${l.sku}`);
    }
    const prev = bySku.get(l.sku);
    if (prev && prev.unitCents !== l.unitCents) {
      throw new Error(`two prices for ${l.sku}`);
    }
    bySku.set(l.sku, prev ? { ...prev, qty: prev.qty + l.qty } : { ...l });
  }
  return [...bySku.values()];
}

// pickWarehouse is the nearest warehouse that can fill the whole line or,
// if none can, the one with the most stock.
export function pickWarehouse(levels: StockLevel[], qty: number): StockLevel | undefined {
  const able = levels.filter((l) => l.available >= qty).sort((a, b) => a.distanceKm - b.distanceKm);
  if (able.length > 0) {
    return able[0];
  }
  const most = [...levels].sort((a, b) => b.available - a.available)[0];
  return most !== undefined && most.available > 0 ? most : undefined;
}

// reserveAll holds the stock for every line, all lines at once: an order
// can have a hundred lines, and one at a time took seconds.
export async function reserveAll(inv: Inventory, orderId: string, lines: Line[]): Promise<Hold[]> {
  return Promise.all(
    lines.map(async (line) => {
      const level = pickWarehouse(await inv.stock(line.sku), line.qty);
      if (level === undefined) {
        throw new OutOfStock(line.sku, line.qty, 0);
      }
      const hold = await inv.reserve({ sku: line.sku, warehouse: level.warehouse, qty: line.qty, ref: orderId });
      if (hold.qty < line.qty) {
        await inv.release(hold.id);
        throw new OutOfStock(line.sku, line.qty, hold.qty);
      }
      return hold;
    }),
  );
}
