import { apiUrl, post, saveFromUrl } from "@/lib/api"

export interface ExportTicket {
  ticket: string
  expiresAt: string
}

export function createExportTicket(accountId?: string): Promise<ExportTicket> {
  return post<ExportTicket>("/export/tickets", accountId ? { accountId } : {})
}

// startExport downloads the archive (or one mailbox) as .tar.gz. The
// session token never goes into a URL: a single-use ticket fetched with it
// does, and the browser streams the file through its download manager.
export async function startExport(accountId?: string): Promise<void> {
  const { ticket } = await createExportTicket(accountId)
  saveFromUrl(apiUrl(`/export/download?ticket=${encodeURIComponent(ticket)}`))
}
