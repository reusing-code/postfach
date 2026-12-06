export type Disposition = "keep" | "archive" | "trash"

export interface TriageTarget {
  key: string
  label: string
  folder: string
}

export interface TriageDestination {
  folder: string
  exists: boolean
}

export interface TriageItem {
  uid: number
  from: { name: string; address: string }
  subject: string
  date: string
  hasAttachments: boolean
  attachments: { name: string; contentType: string }[]
  copyTo: string[]
  disposition: Disposition
  // Where the mail would go when archived; empty when that cannot be resolved.
  archiveFolder: string
  reason: string
}

export interface Proposal {
  uidValidity: number
  canApply: boolean
  llmError?: "llm_failed" | "llm_timeout"
  targets: TriageTarget[]
  trashFolder: string | null
  trashInBackup: boolean
  destinations: TriageDestination[]
  items: TriageItem[]
  hasMore: boolean
  nextAfterUid: number
}

export interface ApplyItem {
  uid: number
  uidValidity: number
  copyTo: string[]
  disposition: Disposition
}

export type ItemResultKind = "applied" | "stale" | "failed" | "not_applied"

export interface ItemResult {
  uid: number
  result: ItemResultKind
  code?: string
}

export interface TriageCounts {
  archive: number
  trash: number
  keep: number
  copies: number
  stale: number
  failed: number
  notApplied: number
}

export interface ApplyResult {
  // Missing when nothing was attempted (no run is logged).
  runId?: string
  state: "succeeded" | "partial" | "failed" | "interrupted"
  items: ItemResult[]
  counts: TriageCounts
}

export interface TriageRun {
  id: string
  state: "running" | "succeeded" | "partial" | "failed" | "interrupted"
  errorCode: string
  startedAt: string
  finishedAt: string | null
  counts: TriageCounts
}

// A mail of the proposal with what the user has chosen so far.
export interface TriageRow {
  item: TriageItem
  checked: boolean
  copyTo: string[]
  disposition: Disposition
}

// A mail can only be applied when something is to be done with it: a copy
// or a disposition other than keep.
export function hasChange(row: TriageRow): boolean {
  return row.copyTo.length > 0 || row.disposition !== "keep"
}

export function toRow(item: TriageItem): TriageRow {
  const row: TriageRow = { item, checked: false, copyTo: item.copyTo, disposition: item.disposition }
  return { ...row, checked: hasChange(row) }
}
