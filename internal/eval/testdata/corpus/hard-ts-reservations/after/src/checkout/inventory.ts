export interface Hold {
  id: string;
  sku: string;
  warehouse: string;
  qty: number;
}

export interface StockLevel {
  warehouse: string;
  available: number;
  distanceKm: number;
}

export interface ReserveRequest {
  sku: string;
  warehouse: string;
  qty: number;
  ref: string;
}

// Inventory is the stock service. A hold keeps stock aside for an order
// until it is committed (the stock is sold) or released (it is back on
// sale).
export interface Inventory {
  stock(sku: string): Promise<StockLevel[]>;
  reserve(req: ReserveRequest): Promise<Hold>;
  release(holdId: string): Promise<void>;
  commit(holdId: string): Promise<void>;
}

export class InventoryError extends Error {
  constructor(
    readonly status: number,
    message: string,
  ) {
    super(`inventory ${status}: ${message}`);
  }
}

export class HttpInventory implements Inventory {
  constructor(
    private readonly baseUrl: string,
    private readonly token: string,
    private readonly timeoutMs = 5000,
  ) {}

  stock(sku: string): Promise<StockLevel[]> {
    return this.call<StockLevel[]>("GET", `/stock/${encodeURIComponent(sku)}`);
  }

  // reserve holds up to req.qty: the hold may be for less when the
  // warehouse has less.
  reserve(req: ReserveRequest): Promise<Hold> {
    return this.call<Hold>("POST", "/holds", req);
  }

  // release is a no-op for a hold that is already gone.
  async release(holdId: string): Promise<void> {
    await this.call<void>("DELETE", `/holds/${encodeURIComponent(holdId)}`, undefined, [404]);
  }

  async commit(holdId: string): Promise<void> {
    await this.call<void>("POST", `/holds/${encodeURIComponent(holdId)}/commit`);
  }

  private async call<T>(method: string, path: string, body?: unknown, alsoOk: number[] = []): Promise<T> {
    const ctrl = new AbortController();
    const timer = setTimeout(() => ctrl.abort(), this.timeoutMs);
    try {
      const res = await fetch(this.baseUrl + path, {
        method,
        headers: {
          authorization: `Bearer ${this.token}`,
          "content-type": "application/json",
        },
        body: body === undefined ? undefined : JSON.stringify(body),
        signal: ctrl.signal,
      });
      if (alsoOk.includes(res.status) || res.status === 204) {
        return undefined as T;
      }
      if (!res.ok) {
        throw new InventoryError(res.status, (await res.text()).slice(0, 200));
      }
      return (await res.json()) as T;
    } finally {
      clearTimeout(timer);
    }
  }
}
