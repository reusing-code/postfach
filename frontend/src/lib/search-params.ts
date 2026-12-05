import { parsePageParam } from "@/lib/pagination"

// SearchState is the search page's state; it lives in the URL so reloads,
// the back button and links from a message keep it.
export interface SearchState {
  q?: string
  accountId?: string
  folder?: string
  dateFrom?: string
  dateTo?: string
  attachments?: boolean
  sortDate?: boolean
  page?: number
}

export const PAGE_SIZE = 50

const isoDate = /^\d{4}-\d{2}-\d{2}$/

function text(value: unknown, max = 512): string | undefined {
  return typeof value === "string" && value.trim() !== "" ? value.slice(0, max) : undefined
}

// parseSearch is the validateSearch of the routes that carry the search:
// anything unexpected is dropped instead of failing.
export function parseSearch(raw: Record<string, unknown>): SearchState {
  const date = (v: unknown) => (typeof v === "string" && isoDate.test(v) ? v : undefined)
  const flag = (v: unknown) => (v === true || v === "true" || v === "1" ? true : undefined)
  const state: SearchState = {
    q: text(raw.q),
    accountId: text(raw.accountId, 64),
    folder: text(raw.folder, 1024),
    dateFrom: date(raw.dateFrom),
    dateTo: date(raw.dateTo),
    attachments: flag(raw.attachments),
    sortDate: flag(raw.sortDate),
    page: parsePageParam(raw.page),
  }
  return Object.fromEntries(Object.entries(state).filter(([, v]) => v !== undefined)) as SearchState
}

// searchQuery is the query string of GET /messages for a state.
export function searchQuery(state: SearchState): string {
  const params = new URLSearchParams()
  if (state.q) params.set("q", state.q)
  if (state.accountId) params.set("accountId", state.accountId)
  if (state.folder) params.set("folder", state.folder)
  if (state.dateFrom) params.set("dateFrom", state.dateFrom)
  if (state.dateTo) params.set("dateTo", state.dateTo)
  if (state.attachments) params.set("hasAttachments", "true")
  if (state.sortDate) params.set("sort", "date")
  params.set("page", String(state.page ?? 1))
  params.set("pageSize", String(PAGE_SIZE))
  return params.toString()
}

export function hasFilters(state: SearchState): boolean {
  return !!(state.accountId || state.folder || state.dateFrom || state.dateTo || state.attachments)
}
