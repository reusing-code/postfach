import { useState } from "react"
import { Link } from "@tanstack/react-router"
import { useTranslation } from "react-i18next"
import { ArrowLeft, ChevronDown, ChevronRight } from "lucide-react"
import { RunCounters } from "@/components/run-counters"
import { RunStatusBadge } from "@/components/run-status-badge"
import { Button } from "@/components/ui/button"
import { Card, CardContent } from "@/components/ui/card"
import { useAccount } from "@/hooks/use-accounts"
import { usePageTitle } from "@/hooks/use-page-title"
import { useAccountRuns, useRun } from "@/hooks/use-runs"
import { formatDateTime } from "@/lib/format"
import type { Run } from "@/types/run"

export function AccountRunsPage({ accountId }: { accountId: string }) {
  const { t } = useTranslation()
  const account = useAccount(accountId)
  const runs = useAccountRuns(accountId)
  const name = account.data?.name ?? ""
  usePageTitle(t("runs.historyTitle", { name }), t("app.title"))

  return (
    <div className="space-y-6">
      <div className="space-y-2">
        <Link to="/accounts" className="inline-flex items-center gap-1 text-sm text-muted-foreground hover:text-foreground">
          <ArrowLeft className="h-4 w-4" aria-hidden />
          {t("nav.accounts")}
        </Link>
        <h1 className="break-words text-2xl font-bold">{t("runs.historyTitle", { name })}</h1>
      </div>
      {runs.isPending && <p className="text-sm text-muted-foreground">{t("common.loading")}</p>}
      {runs.isError && <p role="alert" className="text-sm text-destructive">{t("common.error")}</p>}
      {runs.data?.length === 0 && <p className="text-sm text-muted-foreground">{t("runs.none")}</p>}
      <ul className="space-y-3">
        {runs.data?.map((run) => (
          <li key={run.id}>
            <RunCard run={run} />
          </li>
        ))}
      </ul>
    </div>
  )
}

function RunCard({ run }: { run: Run }) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  return (
    <Card>
      <CardContent className="space-y-2">
        <div className="flex flex-wrap items-center gap-2">
          <RunStatusBadge state={run.state} />
          <span className="text-sm">{formatDateTime(run.startedAt)}</span>
          {run.finishedAt && <span className="text-sm text-muted-foreground">– {formatDateTime(run.finishedAt)}</span>}
          <span className="text-xs text-muted-foreground">{t(`runs.trigger.${run.trigger}`)}</span>
        </div>
        {run.errorCode && <p className="text-sm text-destructive">{codeText(t, run.errorCode)}</p>}
        <RunCounters counters={run} />
        <Button variant="ghost" size="sm" aria-expanded={open} onClick={() => setOpen(!open)}>
          {open ? <ChevronDown className="h-4 w-4" /> : <ChevronRight className="h-4 w-4" />}
          {t("runs.details")}
        </Button>
        {open && <RunDetails runId={run.id} />}
      </CardContent>
    </Card>
  )
}

type TFunc = ReturnType<typeof useTranslation>["t"]

function codeText(t: TFunc, code: string) {
  return t(`errors.${code}`, { defaultValue: code })
}

function RunDetails({ runId }: { runId: string }) {
  const { t } = useTranslation()
  const run = useRun(runId)
  if (!run.data) return <p className="text-sm text-muted-foreground">{t("common.loading")}</p>
  const { folders = [], issues = [] } = run.data
  return (
    <div className="space-y-3 border-t pt-3">
      <ul className="space-y-2">
        {folders.map((f) => (
          <li key={f.folder} className="space-y-1">
            <div className="flex flex-wrap items-center gap-2 text-sm">
              <span className="min-w-0 break-all font-medium">{f.folder}</span>
              <span className="text-xs text-muted-foreground">{t(`runs.folderState.${f.state}`)}</span>
              {f.errorCode && <span className="text-xs text-destructive">{codeText(t, f.errorCode)}</span>}
            </div>
            {f.state !== "missing" && f.state !== "skipped_unchanged" && <RunCounters counters={{ ...f, bytes: 0 }} />}
          </li>
        ))}
      </ul>
      {issues.length > 0 && (
        <div className="space-y-1">
          <h3 className="text-sm font-medium">{t("runs.issues")}</h3>
          <ul className="space-y-1 text-sm">
            {issues.map((i) => (
              <li key={`${i.folder}-${i.uid}-${i.code}`} className="break-all">
                {t("runs.issue", { folder: i.folder, uid: i.uid, code: codeText(t, i.code) })}
              </li>
            ))}
          </ul>
        </div>
      )}
    </div>
  )
}
