import { get } from "@/lib/api"
import { searchQuery, type SearchState } from "@/lib/search-params"
import type { ArchiveFolder, SearchResponse } from "@/types/message"

export function searchMessages(state: SearchState): Promise<SearchResponse> {
  return get<SearchResponse>(`/messages?${searchQuery(state)}`)
}

export async function listArchiveFolders(): Promise<ArchiveFolder[]> {
  const res = await get<{ items: ArchiveFolder[] }>("/archive/folders")
  return res.items
}
