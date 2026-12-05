import { useTranslation } from "react-i18next"
import { formatBytes } from "@/lib/format"
import type { RunCounters as Counters } from "@/types/run"

// RunCounters lists the counters of a run; it wraps on narrow screens.
export function RunCounters({ counters }: { counters: Counters }) {
  const { t } = useTranslation()
  const items: [string, string | number][] = [
    [t("runs.counters.seen"), counters.seen],
    [t("runs.counters.stored"), counters.stored],
    [t("runs.counters.duplicates"), counters.duplicates],
    [t("runs.counters.skipped"), counters.skipped],
    [t("runs.counters.failed"), counters.failed],
    [t("runs.counters.bytes"), formatBytes(counters.bytes)],
  ]
  return (
    <dl className="flex flex-wrap gap-x-4 gap-y-1 text-xs text-muted-foreground">
      {items.map(([label, value]) => (
        <div key={label} className="flex gap-1">
          <dt>{label}</dt>
          <dd className="font-medium text-foreground tabular-nums">{value}</dd>
        </div>
      ))}
    </dl>
  )
}
