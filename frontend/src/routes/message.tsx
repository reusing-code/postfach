import { Link } from "@tanstack/react-router"
import { useTranslation } from "react-i18next"
import { ArrowLeft } from "lucide-react"
import type { SearchState } from "@/lib/search-params"

export function MessagePage({ search }: { messageId: number; search: SearchState }) {
  const { t } = useTranslation()
  return (
    <div className="space-y-4">
      <Link to="/" search={search} className="inline-flex items-center gap-1 text-sm text-muted-foreground hover:text-foreground">
        <ArrowLeft className="h-4 w-4" aria-hidden />
        {t("message.back")}
      </Link>
    </div>
  )
}
