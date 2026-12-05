import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import {
  createAccount,
  deleteAccount,
  getAccount,
  listAccounts,
  loadFolders,
  testConnection,
  updateAccount,
} from "@/lib/accounts-repository"
import { errorMessage } from "@/lib/error-codes"
import { accountKeys } from "@/lib/query-keys"
import { RUN_POLL_MS } from "@/hooks/use-runs"
import type { AccountInput, ConnectionInput, ImportAccountInput } from "@/types/account"

const translatedErrors = { errorMessage }

// The list is polled while any account is queued or running, so progress
// and the end of a run show up without a reload.
export function useAccounts() {
  return useQuery({
    queryKey: accountKeys.list(),
    queryFn: listAccounts,
    refetchInterval: (query) =>
      query.state.data?.some((a) => (a.backup?.state ?? "idle") !== "idle") ? RUN_POLL_MS : false,
  })
}

export function useAccount(id: string) {
  return useQuery({ queryKey: accountKeys.detail(id), queryFn: () => getAccount(id) })
}

export function useCreateAccount() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (input: AccountInput) => createAccount(input),
    onSuccess: () => qc.invalidateQueries({ queryKey: accountKeys.all }),
    meta: translatedErrors,
  })
}

export function useUpdateAccount() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ id, input }: { id: string; input: AccountInput | ImportAccountInput }) => updateAccount(id, input),
    onSuccess: () => qc.invalidateQueries({ queryKey: accountKeys.all }),
    meta: translatedErrors,
  })
}

export function useDeleteAccount() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (id: string) => deleteAccount(id),
    onSuccess: () => qc.invalidateQueries({ queryKey: accountKeys.all }),
    meta: translatedErrors,
  })
}

// The dialog shows the result of the connection test and the folder list
// inline, so neither toasts.
export function useTestConnection() {
  return useMutation({ mutationFn: (input: ConnectionInput) => testConnection(input), meta: { errorToast: false } })
}

export function useLoadFolders() {
  return useMutation({ mutationFn: (input: ConnectionInput) => loadFolders(input), meta: { errorToast: false } })
}
