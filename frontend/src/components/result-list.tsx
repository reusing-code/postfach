import { Link } from "@tanstack/react-router"
import { useTranslation } from "react-i18next"
import { Paperclip } from "lucide-react"
import { Badge } from "@/components/ui/badge"
import { formatShortDate } from "@/lib/format"
import type { SearchState } from "@/lib/search-params"
import type { MessageHit } from "@/types/message"

// ResultList renders hits as plain text (never as HTML). Each row links to
// the message and carries the search, so "back" restores it.
export function ResultList({ items, search }: { items: MessageHit[]; search: SearchState }) {
  const { t } = useTranslation()
  return (
    <ul className="divide-y rounded-md border">
      {items.map((m) => (
        <li key={m.id}>
          <Link
            to="/messages/$messageId"
            params={{ messageId: String(m.id) }}
            search={search}
            className="block min-w-0 space-y-1 px-3 py-3 hover:bg-accent focus-visible:bg-accent focus-visible:outline-none"
          >
            <div className="flex items-baseline gap-2">
              <span className="min-w-0 flex-1 truncate font-medium">{m.from.name || m.from.address || t("message.unknownSender")}</span>
              {m.hasAttachments && <Paperclip className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-label={t("search.hasAttachments")} />}
              <time dateTime={m.date} className="shrink-0 text-xs text-muted-foreground tabular-nums">
                {formatShortDate(m.date)}
              </time>
            </div>
            <p className="truncate text-sm">{m.subject || t("message.noSubject")}</p>
            {m.snippet && <p className="line-clamp-2 text-sm break-words text-muted-foreground">{m.snippet}</p>}
            {m.locations.length > 0 && (
              <div className="flex flex-wrap gap-1">
                {m.locations.map((l) => (
                  <Badge key={`${l.accountId}/${l.folder}`} variant="outline" className="max-w-full truncate font-normal">
                    {l.accountName} · {l.folder}
                  </Badge>
                ))}
              </div>
            )}
          </Link>
        </li>
      ))}
    </ul>
  )
}
