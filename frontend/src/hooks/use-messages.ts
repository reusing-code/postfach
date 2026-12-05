import { keepPreviousData, useMutation, useQuery } from "@tanstack/react-query"
import { errorMessage } from "@/lib/error-codes"
import { downloadAttachment, downloadRaw, getMessage, listArchiveFolders, searchMessages } from "@/lib/messages-repository"
import { messageKeys } from "@/lib/query-keys"
import type { SearchState } from "@/lib/search-params"

export function useMessageSearch(state: SearchState) {
  return useQuery({
    queryKey: messageKeys.search(state),
    queryFn: () => searchMessages(state),
    placeholderData: keepPreviousData,
  })
}

export function useArchiveFolders() {
  return useQuery({ queryKey: messageKeys.folders(), queryFn: listArchiveFolders })
}

// useMessage loads a message; remote is the per-message opt-in for remote
// images, kept only in the page's state.
export function useMessage(id: number, remote: boolean) {
  return useQuery({ queryKey: messageKeys.detail(id, remote), queryFn: () => getMessage(id, remote), placeholderData: keepPreviousData })
}

export function useDownloadAttachment(id: number) {
  return useMutation({ mutationFn: (partId: string) => downloadAttachment(id, partId), meta: { errorMessage } })
}

export function useDownloadRaw(id: number) {
  return useMutation({ mutationFn: () => downloadRaw(id), meta: { errorMessage } })
}
