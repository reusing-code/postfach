import { useTranslation } from "react-i18next"
import { Loader2 } from "lucide-react"
import { RunCounters } from "@/components/run-counters"
import { useRun } from "@/hooks/use-runs"

// RunProgress shows the current folder and counters of a running backup,
// polled while it runs.
export function RunProgress({ runId }: { runId: string }) {
  const { t } = useTranslation()
  const run = useRun(runId)
  if (!run.data) return null
  return (
    <div className="space-y-1" aria-live="polite">
      <p className="flex min-w-0 items-center gap-2 text-sm">
        <Loader2 className="h-4 w-4 shrink-0 animate-spin" aria-hidden />
        <span className="min-w-0 break-all">
          {run.data.currentFolder ? t("runs.currentFolder", { folder: run.data.currentFolder }) : t("runs.connecting")}
        </span>
      </p>
      <RunCounters counters={run.data} />
    </div>
  )
}
