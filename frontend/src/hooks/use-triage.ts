import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { accountKeys, triageKeys } from "@/lib/query-keys"
import { errorMessage } from "@/lib/error-codes"
import {
  applyTriage,
  createTriageRule,
  deleteTriageRule,
  listTriageRules,
  listTriageRuns,
  proposeTriage,
  updateTriageRule,
} from "@/lib/triage-repository"
import type { ApplyItem, TriageRuleInput } from "@/types/triage"

// Both mutations show their errors inline (the page translates the code), so
// neither toasts.
export function usePropose(accountId: string) {
  return useMutation({
    mutationFn: (afterUid?: number) => proposeTriage(accountId, afterUid),
    meta: { errorToast: false },
  })
}

export function useApply(accountId: string) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (items: ApplyItem[]) => applyTriage(accountId, items),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: triageKeys.runs(accountId) })
      void qc.invalidateQueries({ queryKey: accountKeys.all })
    },
    meta: { errorToast: false },
  })
}

export function useTriageRuns(accountId: string) {
  return useQuery({ queryKey: triageKeys.runs(accountId), queryFn: () => listTriageRuns(accountId) })
}

export function useTriageRules(accountId: string) {
  return useQuery({ queryKey: triageKeys.rules(accountId), queryFn: () => listTriageRules(accountId) })
}

// The rule mutations toast their translated errors (rule_exists,
// unknown_target, …); a dialog stays open on failure.
export function useCreateTriageRule(accountId: string) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (input: TriageRuleInput) => createTriageRule(accountId, input),
    onSuccess: () => qc.invalidateQueries({ queryKey: triageKeys.rules(accountId) }),
    meta: { errorMessage },
  })
}

export function useUpdateTriageRule(accountId: string) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ id, input }: { id: string; input: TriageRuleInput }) => updateTriageRule(accountId, id, input),
    onSuccess: () => qc.invalidateQueries({ queryKey: triageKeys.rules(accountId) }),
    meta: { errorMessage },
  })
}

export function useDeleteTriageRule(accountId: string) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (id: string) => deleteTriageRule(accountId, id),
    onSuccess: () => qc.invalidateQueries({ queryKey: triageKeys.rules(accountId) }),
    meta: { errorMessage },
  })
}
