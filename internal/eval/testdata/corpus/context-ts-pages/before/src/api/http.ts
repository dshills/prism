export const http = {
  async get<T>(path: string, query: Record<string, string | number>): Promise<T> {
    const params = new URLSearchParams(Object.entries(query).map(([k, v]) => [k, String(v)]));
    const res = await fetch(`${path}?${params}`);
    if (!res.ok) {
      throw new Error(`GET ${path}: ${res.status}`);
    }
    return (await res.json()) as T;
  },
};
