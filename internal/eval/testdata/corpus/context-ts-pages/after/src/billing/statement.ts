import { listInvoices, type Invoice } from "../api/invoices";

export interface Statement {
  customerId: string;
  invoices: Invoice[];
  totalCents: number;
}

/** Gathers every invoice of a customer into one statement. */
export async function buildStatement(customerId: string): Promise<Statement> {
  const invoices: Invoice[] = [];
  let pages = 1;
  for (let page = 0; page < pages; page++) {
    const result = await listInvoices(customerId, page);
    invoices.push(...result.items);
    pages = result.totalPages;
  }
  const totalCents = invoices.reduce((sum, invoice) => sum + invoice.amountCents, 0);
  return { customerId, invoices, totalCents };
}
