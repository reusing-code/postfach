import { useTranslation } from "react-i18next"
import { RunStatusBadge } from "@/components/run-status-badge"
import { Card, CardContent } from "@/components/ui/card"
import { useTriageRuns } from "@/hooks/use-triage"
import { formatDateTime } from "@/lib/format"
import type { TriageCounts } from "@/types/triage"

export function CountsText({ counts }: { counts: TriageCounts }) {
  const { t } = useTranslation()
  const parts = [
    counts.archive > 0 && t("triage.counts.archive", { count: counts.archive }),
    counts.trash > 0 && t("triage.counts.trash", { count: counts.trash }),
    counts.keep > 0 && t("triage.counts.keep", { count: counts.keep }),
    counts.copies > 0 && t("triage.counts.copies", { count: counts.copies }),
    counts.stale > 0 && t("triage.counts.stale", { count: counts.stale }),
    counts.failed > 0 && t("triage.counts.failed", { count: counts.failed }),
    counts.notApplied > 0 && t("triage.counts.notApplied", { count: counts.notApplied }),
  ].filter(Boolean)
  return <p className="text-sm text-muted-foreground">{parts.length > 0 ? parts.join(", ") : t("triage.counts.nothing")}</p>
}

// The log of applied triage: counts and codes only, the server keeps no mail content.
export function TriageRuns({ accountId }: { accountId: string }) {
  const { t } = useTranslation()
  const runs = useTriageRuns(accountId)
  return (
    <section id="history" className="space-y-3">
      <h2 className="text-lg font-semibold">{t("triage.history")}</h2>
      {runs.isPending && <p className="text-sm text-muted-foreground">{t("common.loading")}</p>}
      {runs.isError && <p role="alert" className="text-sm text-destructive">{t("common.error")}</p>}
      {runs.data?.length === 0 && <p className="text-sm text-muted-foreground">{t("triage.noRuns")}</p>}
      <ul className="space-y-3">
        {runs.data?.map((run) => (
          <li key={run.id}>
            <Card>
              <CardContent className="space-y-1">
                <div className="flex flex-wrap items-center gap-2">
                  <RunStatusBadge state={run.state} />
                  <span className="text-sm">{formatDateTime(run.startedAt)}</span>
                  {run.errorCode && <span className="text-sm text-destructive">{t(`errors.${run.errorCode}`, { defaultValue: run.errorCode })}</span>}
                </div>
                <CountsText counts={run.counts} />
              </CardContent>
            </Card>
          </li>
        ))}
      </ul>
    </section>
  )
}
