import { useTranslation } from "react-i18next"
import { Badge } from "@/components/ui/badge"
import type { BackupActivity, RunState } from "@/types/run"

const variants: Record<RunState | BackupActivity, "default" | "secondary" | "destructive" | "outline"> = {
  running: "default",
  queued: "secondary",
  idle: "outline",
  succeeded: "secondary",
  partial: "outline",
  failed: "destructive",
  interrupted: "outline",
}

export function RunStatusBadge({ state }: { state: RunState | BackupActivity }) {
  const { t } = useTranslation()
  return <Badge variant={variants[state]}>{t(`runs.state.${state}`)}</Badge>
}
