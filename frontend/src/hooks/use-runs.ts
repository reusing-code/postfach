import { useEffect, useRef } from "react"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
import i18n from "@/i18n"
import { errorMessage } from "@/lib/error-codes"
import { accountKeys, runKeys } from "@/lib/query-keys"
import { getRun, listRuns, startBackup, startBackupAll } from "@/lib/runs-repository"
import type { Account } from "@/types/account"

// How often a running backup is polled.
export const RUN_POLL_MS = 2000

export function useStartBackup() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (accountId: string) => startBackup(accountId),
    onSuccess: () => qc.invalidateQueries({ queryKey: accountKeys.all }),
    meta: { errorMessage },
  })
}

export function useStartBackupAll() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: () => startBackupAll(),
    onSuccess: () => qc.invalidateQueries({ queryKey: accountKeys.all }),
    meta: { errorMessage },
  })
}

export function useRun(runId: string | undefined) {
  return useQuery({
    queryKey: runKeys.detail(runId ?? ""),
    queryFn: () => getRun(runId ?? ""),
    enabled: !!runId,
    refetchInterval: (query) => (query.state.data?.state === "running" ? RUN_POLL_MS : false),
  })
}

export function useAccountRuns(accountId: string) {
  return useQuery({ queryKey: runKeys.byAccount(accountId), queryFn: () => listRuns(accountId) })
}

export function isBusy(account: Account): boolean {
  return (account.backup?.state ?? "idle") !== "idle"
}

// useRunFinishedToast reports each backup that ends while the page is open.
// It follows the accounts' backup state from the server, so it also works
// for runs started before a reload or by the scheduler.
export function useRunFinishedToast(accounts: Account[] | undefined) {
  const qc = useQueryClient()
  const busy = useRef(new Map<string, boolean>())
  useEffect(() => {
    if (!accounts) return
    for (const account of accounts) {
      const wasBusy = busy.current.get(account.id) ?? false
      const nowBusy = isBusy(account)
      busy.current.set(account.id, nowBusy)
      if (!wasBusy || nowBusy || !account.lastRun) continue
      const run = account.lastRun
      const values = { name: account.name, stored: run.stored, duplicates: run.duplicates, failed: run.failed }
      const text = i18n.t(`runs.finished.${run.state}`, values)
      if (run.state === "succeeded") toast.success(text)
      else if (run.state === "partial") toast.warning(text)
      else toast.error(text)
      void qc.invalidateQueries({ queryKey: runKeys.byAccount(account.id) })
    }
  }, [accounts, qc])
}
