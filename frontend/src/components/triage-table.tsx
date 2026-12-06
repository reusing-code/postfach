import { useTranslation } from "react-i18next"
import { Paperclip } from "lucide-react"
import { Card, CardContent } from "@/components/ui/card"
import { Checkbox } from "@/components/ui/checkbox"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { formatShortDate } from "@/lib/format"
import type { Disposition, TriageRow, TriageTarget } from "@/types/triage"

const selectClass =
  "h-9 w-full min-w-0 rounded-md border border-input bg-background px-3 text-sm shadow-xs outline-none focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/50"

interface TriageTableProps {
  rows: TriageRow[]
  targets: TriageTarget[]
  trashFolder: string | null
  onChange: (uid: number, patch: Partial<TriageRow>) => void
  disabled?: boolean
}

interface Controls extends Omit<TriageTableProps, "rows"> {
  row: TriageRow
}

// Subjects, senders and attachment names are mail content: only ever React text.
function senderOf(row: TriageRow, fallback: string): string {
  return row.item.from.name || row.item.from.address || fallback
}

function RowCheckbox({ row, onChange, disabled }: Controls) {
  const { t } = useTranslation()
  return (
    <Checkbox
      checked={row.checked}
      disabled={disabled}
      onCheckedChange={(checked) => onChange(row.item.uid, { checked: checked === true })}
      aria-label={t("triage.selectMail", { sender: senderOf(row, t("triage.unknownSender")), subject: row.item.subject })}
    />
  )
}

function SubjectView({ row }: { row: TriageRow }) {
  const { t } = useTranslation()
  const { item } = row
  return (
    <div className="min-w-0 space-y-1">
      <p className="break-words [overflow-wrap:anywhere] font-medium">{item.subject || t("triage.noSubject")}</p>
      {item.hasAttachments && (
        <p className="flex items-start gap-1 text-xs text-muted-foreground">
          <Paperclip className="mt-0.5 h-3.5 w-3.5 shrink-0" aria-label={t("triage.hasAttachments")} />
          <span className="break-words [overflow-wrap:anywhere]">
            {item.attachments.map((a) => a.name || a.contentType).join(", ")}
          </span>
        </p>
      )}
    </div>
  )
}

function TargetsView({ row, targets, onChange, disabled }: Controls) {
  const { t } = useTranslation()
  if (targets.length === 0) return <span className="text-sm text-muted-foreground">–</span>
  return (
    <div className="flex flex-wrap gap-x-4 gap-y-1">
      {targets.map((target) => {
        const checked = row.copyTo.includes(target.key)
        return (
          <label key={target.key} className="flex items-center gap-2 text-sm">
            <Checkbox
              checked={checked}
              disabled={disabled}
              aria-label={t("triage.copyTo", { label: target.label, subject: row.item.subject })}
              onCheckedChange={(next) => {
                const copyTo = next === true ? [...row.copyTo, target.key] : row.copyTo.filter((k) => k !== target.key)
                onChange(row.item.uid, { copyTo })
              }}
            />
            <span className="break-words [overflow-wrap:anywhere]">{target.label}</span>
          </label>
        )
      })}
    </div>
  )
}

function DispositionSelect({ row, trashFolder, onChange, disabled }: Controls) {
  const { t } = useTranslation()
  const { item } = row
  return (
    <select
      className={selectClass}
      value={row.disposition}
      disabled={disabled}
      aria-label={t("triage.dispositionOf", { subject: item.subject })}
      onChange={(e) => onChange(item.uid, { disposition: e.target.value as Disposition })}
    >
      <option value="keep">{t("triage.disposition.keep")}</option>
      <option value="archive" disabled={!item.archiveFolder}>
        {item.archiveFolder ? t("triage.disposition.archiveTo", { folder: item.archiveFolder }) : t("triage.disposition.archive")}
      </option>
      <option value="trash" disabled={trashFolder === null}>
        {t("triage.disposition.trash")}
      </option>
    </select>
  )
}

function ReasonView({ reason }: { reason: string }) {
  const { t } = useTranslation()
  return <span className="text-xs text-muted-foreground">{t(`triage.reason.${reason}`, { defaultValue: reason })}</span>
}

// Cards below md, a table from md.
export function TriageTable({ rows, ...controls }: TriageTableProps) {
  const { t } = useTranslation()
  return (
    <>
      <ul className="space-y-3 md:hidden">
        {rows.map((row) => (
          <li key={row.item.uid}>
            <Card>
              <CardContent className="space-y-3">
                <div className="flex items-start gap-3">
                  <RowCheckbox row={row} {...controls} />
                  <div className="min-w-0 flex-1 space-y-1">
                    <div className="flex flex-wrap items-baseline justify-between gap-x-2 text-sm">
                      <span className="break-words [overflow-wrap:anywhere] font-medium">{senderOf(row, t("triage.unknownSender"))}</span>
                      <span className="text-xs text-muted-foreground">{formatShortDate(row.item.date)}</span>
                    </div>
                    <SubjectView row={row} />
                    <ReasonView reason={row.item.reason} />
                  </div>
                </div>
                <TargetsView row={row} {...controls} />
                <DispositionSelect row={row} {...controls} />
              </CardContent>
            </Card>
          </li>
        ))}
      </ul>

      <div className="hidden md:block">
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead className="w-8" />
              <TableHead>{t("triage.columns.from")}</TableHead>
              <TableHead>{t("triage.columns.subject")}</TableHead>
              <TableHead>{t("triage.columns.copyTo")}</TableHead>
              <TableHead className="w-48">{t("triage.columns.action")}</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {rows.map((row) => (
              <TableRow key={row.item.uid}>
                <TableCell><RowCheckbox row={row} {...controls} /></TableCell>
                <TableCell className="max-w-48 whitespace-normal">
                  <p className="break-words [overflow-wrap:anywhere]">{senderOf(row, t("triage.unknownSender"))}</p>
                  <p className="text-xs text-muted-foreground">{formatShortDate(row.item.date)}</p>
                </TableCell>
                <TableCell className="max-w-md whitespace-normal">
                  <SubjectView row={row} />
                  <ReasonView reason={row.item.reason} />
                </TableCell>
                <TableCell className="whitespace-normal"><TargetsView row={row} {...controls} /></TableCell>
                <TableCell><DispositionSelect row={row} {...controls} /></TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      </div>
    </>
  )
}
