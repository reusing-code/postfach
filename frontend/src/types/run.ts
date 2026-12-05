export type RunState = "running" | "succeeded" | "partial" | "failed" | "interrupted"
export type RunTrigger = "manual" | "all" | "schedule"
export type BackupActivity = "idle" | "queued" | "running"
export type FolderState = "running" | "done" | "failed" | "missing" | "skipped_unchanged"

export interface RunCounters {
  seen: number
  fetched: number
  stored: number
  duplicates: number
  skipped: number
  failed: number
  bytes: number
}

export interface FolderResult extends Omit<RunCounters, "bytes"> {
  folder: string
  state: FolderState
  errorCode: string
}

export interface RunIssue {
  folder: string
  uid: number
  code: "too_large" | "fetch_refused" | "given_up"
}

export interface Run extends RunCounters {
  id: string
  accountId: string
  trigger: RunTrigger
  state: RunState
  errorCode: string
  currentFolder: string
  startedAt: string
  finishedAt: string | null
  folders?: FolderResult[]
  issues?: RunIssue[]
}

export interface BackupStatus {
  state: BackupActivity
  runId?: string
}
