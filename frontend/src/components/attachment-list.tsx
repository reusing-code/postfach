import { useTranslation } from "react-i18next"
import { Download, Paperclip } from "lucide-react"
import { Button } from "@/components/ui/button"
import { useDownloadAttachment } from "@/hooks/use-messages"
import { formatBytes } from "@/lib/format"
import type { MessageAttachment } from "@/types/message"

// AttachmentList downloads through the API client (bearer header, blob), so
// no token ever goes into a URL. Inline images are shown in the body and
// listed only when they have a name.
export function AttachmentList({ messageId, attachments }: { messageId: number; attachments: MessageAttachment[] }) {
  const { t } = useTranslation()
  const download = useDownloadAttachment(messageId)
  const shown = attachments.filter((a) => !a.inline || a.fileName)
  if (shown.length === 0) return null
  return (
    <section aria-label={t("message.attachments")} className="space-y-2">
      <h2 className="flex items-center gap-1 text-sm font-medium">
        <Paperclip className="h-4 w-4" aria-hidden />
        {t("message.attachmentCount", { count: shown.length })}
      </h2>
      <ul className="grid gap-2 sm:grid-cols-2">
        {shown.map((a) => {
          const name = a.fileName || t("message.unnamedAttachment", { part: a.partId })
          return (
            <li key={a.partId}>
              <Button
                variant="outline"
                className="h-auto w-full justify-start gap-2 py-2 text-left whitespace-normal"
                disabled={download.isPending}
                onClick={() => download.mutate(a.partId)}
                aria-label={t("message.downloadNamed", { name })}
              >
                <Download className="h-4 w-4 shrink-0" />
                <span className="min-w-0 flex-1">
                  <span className="block break-all">{name}</span>
                  <span className="block text-xs text-muted-foreground">
                    {a.contentType} · {formatBytes(a.size)}
                  </span>
                </span>
              </Button>
            </li>
          )
        })}
      </ul>
    </section>
  )
}
