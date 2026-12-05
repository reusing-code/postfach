import { get, post } from "@/lib/api"
import type { Run } from "@/types/run"

export function startBackup(accountId: string): Promise<{ runId: string }> {
  return post<{ runId: string }>(`/accounts/${accountId}/backup`, undefined)
}

export function startBackupAll(): Promise<{ queued: string[] }> {
  return post<{ queued: string[] }>("/backup", undefined)
}

export async function listRuns(accountId: string): Promise<Run[]> {
  const res = await get<{ items: Run[] }>(`/accounts/${accountId}/runs`)
  return res.items
}

export function getRun(runId: string): Promise<Run> {
  return get<Run>(`/runs/${runId}`)
}
