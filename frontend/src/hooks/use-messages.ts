import { keepPreviousData, useQuery } from "@tanstack/react-query"
import { listArchiveFolders, searchMessages } from "@/lib/messages-repository"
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
