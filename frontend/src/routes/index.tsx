import { useEffect, useState } from "react"
import { createRoute, Link, useNavigate } from "@tanstack/react-router"
import { useTranslation } from "react-i18next"
import { Search } from "lucide-react"
import { Pager } from "@/components/pager"
import { ResultList } from "@/components/result-list"
import { SearchFilters } from "@/components/search-filters"
import { Button } from "@/components/ui/button"
import { Card, CardContent } from "@/components/ui/card"
import { Input } from "@/components/ui/input"
import { useAccounts } from "@/hooks/use-accounts"
import { useArchiveFolders, useMessageSearch } from "@/hooks/use-messages"
import { usePageTitle } from "@/hooks/use-page-title"
import { errorMessage } from "@/lib/error-codes"
import { pageCountOf } from "@/lib/pagination"
import { PAGE_SIZE, parseSearch, type SearchState } from "@/lib/search-params"
import { rootRoute } from "./__root"

export const indexRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/",
  validateSearch: parseSearch,
  component: function SearchRoute() {
    const search = indexRoute.useSearch()
    const navigate = useNavigate()
    return <SearchPage search={search} onSearchChange={(next) => void navigate({ to: "/", search: next, replace: true })} />
  },
})

const DEBOUNCE_MS = 300

interface SearchPageProps {
  search: SearchState
  onSearchChange: (next: SearchState) => void
}

export function SearchPage({ search, onSearchChange }: SearchPageProps) {
  const { t } = useTranslation()
  usePageTitle(t("nav.search"), t("app.title"))
  const accounts = useAccounts()
  const folders = useArchiveFolders()
  const results = useMessageSearch(search)
  const [text, setText] = useState(search.q ?? "")

  // A changed q in the URL (back button, link) replaces the typed text.
  const [urlQ, setUrlQ] = useState(search.q)
  if (search.q !== urlQ) {
    setUrlQ(search.q)
    if ((text.trim() || undefined) !== search.q) setText(search.q ?? "")
  }

  useEffect(() => {
    const q = text.trim() || undefined
    if (q === search.q) return
    const timer = setTimeout(() => onSearchChange({ ...search, q, page: undefined }), DEBOUNCE_MS)
    return () => clearTimeout(timer)
  }, [text, search, onSearchChange])

  const change = (patch: Partial<SearchState>) => onSearchChange({ ...search, ...patch, page: undefined })
  const noAccounts = accounts.isSuccess && accounts.data.length === 0
  const data = results.data
  const pageCount = data ? pageCountOf(data.total, PAGE_SIZE) : 1

  return (
    <div className="space-y-4">
      <h1 className="sr-only">{t("nav.search")}</h1>
      <search>
      <form
        className="relative"
        onSubmit={(e) => {
          e.preventDefault()
          change({ q: text.trim() || undefined })
        }}
      >
        <Search className="pointer-events-none absolute top-1/2 left-3 h-4 w-4 -translate-y-1/2 text-muted-foreground" aria-hidden />
        <Input
          type="search"
          aria-label={t("search.label")}
          placeholder={t("search.placeholder")}
          value={text}
          onChange={(e) => setText(e.target.value)}
          className="h-11 pl-9 text-base md:text-sm"
          enterKeyHint="search"
        />
      </form>
      </search>
      <SearchFilters state={search} onChange={change} accounts={accounts.data ?? []} folders={folders.data ?? []} />

      {noAccounts ? (
        <Card>
          <CardContent className="space-y-3 py-6 text-center">
            <p className="text-muted-foreground">{t("search.noAccounts")}</p>
            <Button asChild>
              <Link to="/accounts">{t("search.addAccount")}</Link>
            </Button>
          </CardContent>
        </Card>
      ) : (
        <>
          {data && (
            <div className="flex flex-wrap items-center justify-between gap-2 text-sm text-muted-foreground">
              <span aria-live="polite">{t("search.total", { count: data.total })}</span>
              {search.q && (
                <label className="flex items-center gap-2">
                  {t("search.sort.label")}
                  <select
                    className="h-8 rounded-md border border-input bg-background px-2 text-sm"
                    value={search.sortDate ? "date" : "relevance"}
                    onChange={(e) => change({ sortDate: e.target.value === "date" || undefined })}
                  >
                    <option value="relevance">{t("search.sort.relevance")}</option>
                    <option value="date">{t("search.sort.date")}</option>
                  </select>
                </label>
              )}
            </div>
          )}
          {results.isError && <p role="alert" className="text-sm text-destructive">{errorMessage(results.error)}</p>}
          {results.isPending && <p className="text-sm text-muted-foreground">{t("common.loading")}</p>}
          {data && data.items.length === 0 && <p className="py-6 text-center text-muted-foreground">{t("search.noResults")}</p>}
          {data && data.items.length > 0 && (
            <div className={results.isPlaceholderData ? "opacity-60" : undefined} aria-busy={results.isPlaceholderData}>
              <ResultList items={data.items} search={search} />
            </div>
          )}
          <Pager
            page={search.page ?? 1}
            pageCount={pageCount}
            label={t("search.pages")}
            disabled={results.isPlaceholderData}
            onChange={(page) => {
              onSearchChange({ ...search, page: page > 1 ? page : undefined })
              window.scrollTo({ top: 0 })
            }}
          />
        </>
      )}
    </div>
  )
}
