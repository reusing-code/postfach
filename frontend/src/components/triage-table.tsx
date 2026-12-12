import { useTranslation } from "react-i18next"
import { ListPlus, Paperclip } from "lucide-react"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Card, CardContent } from "@/components/ui/card"
import { Checkbox } from "@/components/ui/checkbox"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { formatShortDate } from "@/lib/format"
import { trashBlocked } from "@/types/triage"
import type { Disposition, TriageRow, TriageTarget } from "@/types/triage"

const selectClass =
  "h-9 w-full min-w-0 rounded-md border border-input bg-background px-3 text-sm shadow-xs outline-none focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/50"

interface TriageTableProps {
  rows: TriageRow[]
  targets: TriageTarget[]
  trashFolder: string | null
  // Gmail: no copies together with Trash (see trashBlocked).
  gmail: boolean
  // The targets are folders of a copy mailbox: their copies are independent mails.
  remoteCopies?: boolean
  onChange: (uid: number, patch: Partial<TriageRow>) => void
  // Opens the rule dialog prefilled from the mail and the current choice.
  onMakeRule?: (row: TriageRow) => void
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

function TargetsView({ row, targets, gmail, remoteCopies, onChange, disabled }: Controls) {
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
              disabled={disabled || (gmail && !remoteCopies && row.disposition === "trash")}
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

function DispositionSelect({ row, trashFolder, gmail, remoteCopies, onChange, disabled }: Controls) {
  const { t } = useTranslation()
  const { item } = row
  const blocked = trashBlocked(row, gmail, remoteCopies)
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
      <option value="trash" disabled={trashFolder === null || blocked}>
        {blocked && trashFolder !== null ? t("triage.disposition.trashNotWithCopies") : t("triage.disposition.trash")}
      </option>
    </select>
  )
}

// The source and the reason of the proposal: a rule or the AI made it.
function ReasonView({ row }: { row: TriageRow }) {
  const { t } = useTranslation()
  const { source, reason } = row.item
  return (
    <span className="flex flex-wrap items-center gap-2">
      {source !== "none" && <Badge variant={source === "rule" ? "default" : "secondary"}>{t(`triage.source.${source}`)}</Badge>}
      <span className="text-xs text-muted-foreground">{t(`triage.reason.${reason}`, { defaultValue: reason })}</span>
    </span>
  )
}

function MakeRuleButton({ row, onMakeRule, disabled }: Controls) {
  const { t } = useTranslation()
  if (!onMakeRule || !row.item.from.address) return null
  return (
    <Button
      variant="ghost"
      size="icon"
      disabled={disabled}
      onClick={() => onMakeRule(row)}
      aria-label={t("triage.makeRuleFor", { sender: row.item.from.address, subject: row.item.subject })}
      title={t("triage.makeRule")}
    >
      <ListPlus className="h-4 w-4" />
    </Button>
  )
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
                    <ReasonView row={row} />
                  </div>
                  <MakeRuleButton row={row} {...controls} />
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
              {controls.onMakeRule && <TableHead className="w-10" />}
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
                  <ReasonView row={row} />
                </TableCell>
                <TableCell className="whitespace-normal"><TargetsView row={row} {...controls} /></TableCell>
                <TableCell><DispositionSelect row={row} {...controls} /></TableCell>
                {controls.onMakeRule && <TableCell><MakeRuleButton row={row} {...controls} /></TableCell>}
              </TableRow>
            ))}
          </TableBody>
        </Table>
      </div>
    </>
  )
}
