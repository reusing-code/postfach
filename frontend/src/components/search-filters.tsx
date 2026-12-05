import { useState } from "react"
import { useTranslation } from "react-i18next"
import { SlidersHorizontal, X } from "lucide-react"
import { Button } from "@/components/ui/button"
import { Checkbox } from "@/components/ui/checkbox"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { hasFilters, type SearchState } from "@/lib/search-params"
import { cn } from "@/lib/utils"
import type { Account } from "@/types/account"
import type { ArchiveFolder } from "@/types/message"

interface SearchFiltersProps {
  state: SearchState
  onChange: (patch: Partial<SearchState>) => void
  accounts: Account[]
  folders: ArchiveFolder[]
}

const selectClass =
  "h-9 w-full min-w-0 rounded-md border border-input bg-background px-3 text-sm shadow-xs outline-none focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/50"

// SearchFilters are native controls (native pickers on phones). Below md
// they are collapsed behind the "Filters" button.
export function SearchFilters({ state, onChange, accounts, folders }: SearchFiltersProps) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const active = hasFilters(state)
  const accountFolders = folders.filter((f) => f.accountId === state.accountId)

  return (
    <div className="space-y-3">
      <div className="flex items-center gap-2 md:hidden">
        <Button type="button" variant="outline" size="sm" aria-expanded={open} aria-controls="search-filters" onClick={() => setOpen(!open)}>
          <SlidersHorizontal className="h-4 w-4" />
          {active ? t("search.filters.titleActive") : t("search.filters.title")}
        </Button>
      </div>
      <div
        id="search-filters"
        className={cn("grid gap-3 sm:grid-cols-2 md:grid-cols-[repeat(4,minmax(0,1fr))_auto] md:items-end", open ? "grid" : "hidden md:grid")}
      >
        <div className="space-y-1">
          <Label htmlFor="filter-account">{t("search.filters.account")}</Label>
          <select
            id="filter-account"
            className={selectClass}
            value={state.accountId ?? ""}
            onChange={(e) => onChange({ accountId: e.target.value || undefined, folder: undefined })}
          >
            <option value="">{t("search.filters.allAccounts")}</option>
            {accounts.map((a) => (
              <option key={a.id} value={a.id}>
                {a.kind === "import" ? t("search.filters.importAccount", { name: a.name }) : a.name}
              </option>
            ))}
          </select>
        </div>
        <div className="space-y-1">
          <Label htmlFor="filter-folder">{t("search.filters.folder")}</Label>
          <select
            id="filter-folder"
            className={selectClass}
            value={state.folder ?? ""}
            disabled={!state.accountId}
            onChange={(e) => onChange({ folder: e.target.value || undefined })}
          >
            <option value="">{t("search.filters.allFolders")}</option>
            {accountFolders.map((f) => (
              <option key={f.folder} value={f.folder}>
                {t("search.filters.folderCount", { folder: f.folder, count: f.messages })}
              </option>
            ))}
          </select>
        </div>
        <div className="space-y-1">
          <Label htmlFor="filter-from">{t("search.filters.dateFrom")}</Label>
          <Input id="filter-from" type="date" value={state.dateFrom ?? ""} max={state.dateTo} onChange={(e) => onChange({ dateFrom: e.target.value || undefined })} />
        </div>
        <div className="space-y-1">
          <Label htmlFor="filter-to">{t("search.filters.dateTo")}</Label>
          <Input id="filter-to" type="date" value={state.dateTo ?? ""} min={state.dateFrom} onChange={(e) => onChange({ dateTo: e.target.value || undefined })} />
        </div>
        <div className="flex h-9 items-center gap-2">
          <Checkbox id="filter-attachments" checked={!!state.attachments} onCheckedChange={(c) => onChange({ attachments: c === true || undefined })} />
          <Label htmlFor="filter-attachments">{t("search.filters.attachments")}</Label>
        </div>
        {active && (
          <Button
            type="button"
            variant="ghost"
            size="sm"
            className="justify-self-start"
            onClick={() => onChange({ accountId: undefined, folder: undefined, dateFrom: undefined, dateTo: undefined, attachments: undefined })}
          >
            <X className="h-4 w-4" />
            {t("search.filters.clear")}
          </Button>
        )}
      </div>
    </div>
  )
}
