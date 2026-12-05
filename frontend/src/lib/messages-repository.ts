import { download, get } from "@/lib/api"
import { searchQuery, type SearchState } from "@/lib/search-params"
import type { ArchiveFolder, MessageDetail, SearchResponse } from "@/types/message"

export function searchMessages(state: SearchState): Promise<SearchResponse> {
  return get<SearchResponse>(`/messages?${searchQuery(state)}`)
}

export async function listArchiveFolders(): Promise<ArchiveFolder[]> {
  const res = await get<{ items: ArchiveFolder[] }>("/archive/folders")
  return res.items
}

export function getMessage(id: number, remote: boolean): Promise<MessageDetail> {
  return get<MessageDetail>(`/messages/${id}${remote ? "?remote=1" : ""}`)
}

export function downloadAttachment(id: number, partId: string): Promise<void> {
  return download(`/messages/${id}/attachments/${encodeURIComponent(partId)}`, `attachment-${partId}`)
}

export function downloadRaw(id: number): Promise<void> {
  return download(`/messages/${id}/raw`, `message-${id}.eml`)
}
