import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { accountKeys, triageKeys } from "@/lib/query-keys"
import { applyTriage, listTriageRuns, proposeTriage } from "@/lib/triage-repository"
import type { ApplyItem } from "@/types/triage"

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
