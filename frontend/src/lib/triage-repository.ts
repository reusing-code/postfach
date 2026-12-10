import { del, get, post, put } from "@/lib/api"
import type { ApplyItem, ApplyResult, Proposal, TriageRule, TriageRuleInput, TriageRun } from "@/types/triage"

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

export async function listTriageRules(accountId: string): Promise<TriageRule[]> {
  const res = await get<{ items: TriageRule[] }>(`/accounts/${accountId}/triage/rules`)
  return res.items
}

export function createTriageRule(accountId: string, input: TriageRuleInput): Promise<TriageRule> {
  return post<TriageRule>(`/accounts/${accountId}/triage/rules`, input)
}

export function updateTriageRule(accountId: string, ruleId: string, input: TriageRuleInput): Promise<TriageRule> {
  return put<TriageRule>(`/accounts/${accountId}/triage/rules/${ruleId}`, input)
}

export function deleteTriageRule(accountId: string, ruleId: string): Promise<void> {
  return del(`/accounts/${accountId}/triage/rules/${ruleId}`)
}
