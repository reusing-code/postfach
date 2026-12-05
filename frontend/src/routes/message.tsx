import { useState } from "react"
import { Link } from "@tanstack/react-router"
import { useTranslation } from "react-i18next"
import { ArrowLeft, FileDown, ImageOff } from "lucide-react"
import { AttachmentList } from "@/components/attachment-list"
import { MessageBodyFrame } from "@/components/message-body-frame"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { useDownloadRaw, useMessage } from "@/hooks/use-messages"
import { usePageTitle } from "@/hooks/use-page-title"
import { errorMessage } from "@/lib/error-codes"
import { formatDateTime } from "@/lib/format"
import { linkify } from "@/lib/linkify"
import type { SearchState } from "@/lib/search-params"
import type { Address, MessageDetail } from "@/types/message"

function formatAddress(a: Address): string {
  if (a.name && a.address) return `${a.name} <${a.address}>`
  return a.name || a.address
}

export function MessagePage({ messageId, search }: { messageId: number; search: SearchState }) {
  const { t } = useTranslation()
  // Remote content is a per-message, per-visit decision; it is not stored.
  // Keyed by the ID because the router reuses this component across messages.
  const [remoteFor, setRemoteFor] = useState<number | null>(null)
  const remote = remoteFor === messageId
  const message = useMessage(messageId, remote)
  const data = message.data
  usePageTitle(data?.subject || t("message.title"), t("app.title"))

  return (
    <article className="min-w-0 space-y-4">
      <Link to="/" search={search} className="inline-flex items-center gap-1 text-sm text-muted-foreground hover:text-foreground">
        <ArrowLeft className="h-4 w-4" aria-hidden />
        {t("message.back")}
      </Link>
      {message.isPending && <p className="text-sm text-muted-foreground">{t("common.loading")}</p>}
      {message.isError && <p role="alert" className="text-sm text-destructive">{errorMessage(message.error)}</p>}
      {data && <MessageContent message={data} remote={remote} onShowRemote={() => setRemoteFor(messageId)} />}
    </article>
  )
}

function MessageContent({ message, remote, onShowRemote }: { message: MessageDetail; remote: boolean; onShowRemote: () => void }) {
  const { t } = useTranslation()
  const downloadRaw = useDownloadRaw(message.id)
  const recipients = (label: string, list: Address[]) =>
    list.length > 0 && (
      <div className="flex gap-2">
        <dt className="shrink-0 text-muted-foreground">{label}</dt>
        <dd className="min-w-0 break-all">{list.map(formatAddress).join(", ")}</dd>
      </div>
    )

  return (
    <>
      <header className="space-y-3 border-b pb-4">
        <h1 className="text-xl font-bold break-words">{message.subject || t("message.noSubject")}</h1>
        <dl className="space-y-1 text-sm">
          <div className="flex gap-2">
            <dt className="shrink-0 text-muted-foreground">{t("message.from")}</dt>
            <dd className="min-w-0 break-all">{formatAddress(message.from) || t("message.unknownSender")}</dd>
          </div>
          {recipients(t("message.to"), message.to)}
          {recipients(t("message.cc"), message.cc)}
          <div className="flex gap-2">
            <dt className="shrink-0 text-muted-foreground">{t("message.date")}</dt>
            <dd>
              <time dateTime={message.date}>{formatDateTime(message.date)}</time>
            </dd>
          </div>
        </dl>
        <div className="flex flex-wrap items-center gap-2">
          {message.locations.map((l) => (
            <Badge key={`${l.accountId}/${l.folder}/${l.uid ?? ""}/${l.fileName ?? ""}`} variant="outline" className="max-w-full truncate font-normal">
              {l.accountName} · {l.folder}
            </Badge>
          ))}
          <Button variant="outline" size="sm" className="ml-auto" disabled={downloadRaw.isPending} onClick={() => downloadRaw.mutate()}>
            <FileDown className="h-4 w-4" />
            {t("message.downloadRaw")}
          </Button>
        </div>
      </header>

      <AttachmentList messageId={message.id} attachments={message.attachments} />

      {message.remoteContentBlocked > 0 && !remote && (
        <output className="flex flex-wrap items-center gap-2 rounded-md border border-amber-300 bg-amber-50 px-3 py-2 text-sm text-amber-900 dark:border-amber-700 dark:bg-amber-950 dark:text-amber-100">
          <ImageOff className="h-4 w-4 shrink-0" aria-hidden />
          <span className="min-w-0 flex-1">{t("message.remoteBlocked", { count: message.remoteContentBlocked })}</span>
          <Button size="sm" variant="outline" onClick={onShowRemote}>
            {t("message.showRemote")}
          </Button>
        </output>
      )}

      <MessageBody message={message} remote={remote} />
    </>
  )
}

function MessageBody({ message, remote }: { message: MessageDetail; remote: boolean }) {
  const { t } = useTranslation()
  if (message.html) return <MessageBodyFrame html={message.html} remote={remote} />
  if (message.text.trim()) {
    return (
      <div className="space-y-2">
        {message.broken && <p className="text-sm text-muted-foreground">{t("message.broken")}</p>}
        <pre className="font-sans text-sm whitespace-pre-wrap break-words [overflow-wrap:anywhere]">
          {linkify(message.text).map((part, i) =>
            part.type === "link" ? (
              <a key={i} href={part.href} target="_blank" rel="noopener noreferrer" className="text-primary underline underline-offset-2">
                {part.text}
              </a>
            ) : (
              part.text
            ),
          )}
        </pre>
        {message.textTruncated && <p className="text-sm text-muted-foreground">{t("message.truncated")}</p>}
      </div>
    )
  }
  return <p className="py-6 text-center text-muted-foreground">{t("message.noContent")}</p>
}
