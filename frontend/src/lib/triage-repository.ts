import { get, post } from "@/lib/api"
import type { ApplyItem, ApplyResult, Proposal, TriageRun } from "@/types/triage"

// Reads the inbox and asks the AI; nothing is changed. afterUid continues a
// previous answer that had hasMore.
export function proposeTriage(accountId: string, afterUid?: number): Promise<Proposal> {
  return post<Proposal>(`/accounts/${accountId}/triage`, afterUid ? { afterUid } : {})
}

export function applyTriage(accountId: string, items: ApplyItem[]): Promise<ApplyResult> {
  return post<ApplyResult>(`/accounts/${accountId}/triage/apply`, { items })
}

export async function listTriageRuns(accountId: string): Promise<TriageRun[]> {
  const res = await get<{ items: TriageRun[] }>(`/accounts/${accountId}/triage/runs`)
  return res.items
}
