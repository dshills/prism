import { http } from "./http";

export interface Invoice {
  id: string;
  customerId: string;
  amountCents: number;
}

export interface InvoicePage {
  items: Invoice[];
  totalPages: number;
}

/**
 * One page of a customer's invoices. Pages are numbered from 1, and the
 * server answers a page below that with the first one.
 */
export async function listInvoices(customerId: string, page: number): Promise<InvoicePage> {
  return http.get<InvoicePage>(`/customers/${customerId}/invoices`, { page });
}
