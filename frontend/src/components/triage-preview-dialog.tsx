import { useState } from "react"
import type { MouseEvent } from "react"
import { useTranslation } from "react-i18next"
import { AlertTriangle } from "lucide-react"
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog"
import { summarize } from "@/lib/triage-summary"
import type { TriageDestination, TriageRow, TriageTarget } from "@/types/triage"

interface TriagePreviewDialogProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  rows: TriageRow[]
  targets: TriageTarget[]
  trashFolder: string | null
  trashInBackup: boolean
  destinations: TriageDestination[]
  // The copy mailbox the target folders belong to, when not this mailbox.
  copyAccountName?: string
  // Only this confirmation sends the apply request; the dialog stays open
  // until the returned promise settles.
  onConfirm: () => Promise<unknown>
}

export function TriagePreviewDialog({ open, onOpenChange, rows, targets, trashFolder, trashInBackup, destinations, copyAccountName, onConfirm }: TriagePreviewDialogProps) {
  const { t } = useTranslation()
  const [pending, setPending] = useState(false)
  const summary = summarize(rows, targets, trashFolder, destinations, copyAccountName !== undefined)

  async function handleConfirm(event: MouseEvent) {
    event.preventDefault()
    setPending(true)
    try {
      await onConfirm()
      onOpenChange(false)
    } catch {
      // The error is shown on the page behind the dialog, where the user
      // cannot see it while the dialog is open: close the dialog.
      onOpenChange(false)
    } finally {
      setPending(false)
    }
  }

  return (
    <AlertDialog open={open} onOpenChange={(next) => { if (!pending) onOpenChange(next) }}>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>{t("triage.preview.title")}</AlertDialogTitle>
          <AlertDialogDescription>{t("triage.preview.warning")}</AlertDialogDescription>
        </AlertDialogHeader>
        <ul className="list-disc space-y-1 pl-5 text-sm">
          {summary.copies.map((c) => (
            <li key={c.label}>{t("triage.preview.copied", { count: c.count, label: c.label })}</li>
          ))}
          {summary.archive.map((a) => (
            <li key={a.folder}>{t("triage.preview.archived", { count: a.count, folder: a.folder })}</li>
          ))}
          {summary.trash > 0 && <li>{t("triage.preview.trashed", { count: summary.trash, folder: trashFolder ?? "" })}</li>}
        </ul>
        {summary.create.length > 0 && (
          <div className="space-y-1 text-sm">
            <p className="font-medium">{t("triage.preview.create")}</p>
            <ul className="list-disc pl-5">
              {summary.create.map((folder) => (
                <li key={folder} className="break-all">{folder}</li>
              ))}
            </ul>
          </div>
        )}
        {summary.remoteTargets.length > 0 && (
          <div className="space-y-1 text-sm">
            <p className="font-medium">{t("triage.preview.remote", { name: copyAccountName ?? "" })}</p>
            <ul className="list-disc pl-5">
              {summary.remoteTargets.map((folder) => (
                <li key={folder} className="break-all">{folder}</li>
              ))}
            </ul>
          </div>
        )}
        {summary.trash > 0 && trashInBackup && (
          <p role="alert" className="flex items-start gap-2 text-sm text-destructive">
            <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" aria-hidden />
            {t("triage.trashInBackup")}
          </p>
        )}
        <AlertDialogFooter>
          <AlertDialogCancel disabled={pending}>{t("common.cancel")}</AlertDialogCancel>
          <AlertDialogAction onClick={(event) => void handleConfirm(event)} disabled={pending}>
            {t("triage.preview.confirm", { count: rows.length })}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  )
}
