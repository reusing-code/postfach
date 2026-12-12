import { useTranslation } from "react-i18next"
import { AlertTriangle, Plus, Trash2 } from "lucide-react"
import { FolderInput } from "@/components/folder-input"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { DEFAULT_ARCHIVE_PATTERN, MAX_KONTOR_TARGETS } from "@/types/account"
import type { RemoteFolder, TriageSettings } from "@/types/account"

const selectClass =
  "h-9 w-full min-w-0 rounded-md border border-input bg-background px-3 text-sm shadow-xs outline-none focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/50"

export interface CopyAccountOption {
  id: string
  name: string
}

// "Load folders" of the copy mailbox, run by the dialog with that
// mailbox's stored connection.
export interface CopyFolders {
  folders?: RemoteFolder[]
  load: () => void
  pending: boolean
  error?: string
}

interface TriageSettingsFieldsProps {
  value: TriageSettings
  onChange: (value: TriageSettings) => void
  // The folders of "Load folders": suggestions, and the detected Trash folder.
  folders?: RemoteFolder[]
  // The other IMAP mailboxes of the user that can hold the copy targets.
  copyAccounts?: CopyAccountOption[]
  // Folder suggestions of the chosen copy mailbox.
  copyFolders?: CopyFolders
  // Messages (already translated) of the label field per target index.
  labelErrors?: (string | undefined)[]
  patternError?: string
}

function selectableNames(folders?: RemoteFolder[]): string[] | undefined {
  return folders?.filter((f) => f.selectable).map((f) => f.name)
}

export function TriageSettingsFields({ value, onChange, folders, copyAccounts = [], copyFolders, labelErrors = [], patternError }: TriageSettingsFieldsProps) {
  const { t } = useTranslation()
  const names = selectableNames(folders)
  const detectedTrash = folders?.find((f) => f.selectable && f.specialUse.includes("trash"))?.name
  const copyAccountId = value.copyAccountId ?? ""
  const copyAccount = copyAccounts.find((a) => a.id === copyAccountId)
  const copyAccountGone = copyAccountId !== "" && !copyAccount
  // The paperless and Kontor folders are folders of the copy mailbox when one is chosen.
  const targetNames = copyAccountId === "" ? names : selectableNames(copyFolders?.folders)

  const set = (patch: Partial<TriageSettings>) => onChange({ ...value, ...patch })
  const setTarget = (index: number, patch: Partial<TriageSettings["kontorFolders"][number]>) =>
    set({ kontorFolders: value.kontorFolders.map((tgt, i) => (i === index ? { ...tgt, ...patch } : tgt)) })

  return (
    <fieldset className="space-y-4 rounded-md border p-3">
      <legend className="px-1 text-sm font-medium">{t("accounts.triage.title")}</legend>
      <p className="text-sm text-muted-foreground">{t("accounts.triage.hint")}</p>

      <div className="space-y-1">
        <Label htmlFor="triage-copy-account">{t("accounts.triage.copyAccount")}</Label>
        <select
          id="triage-copy-account"
          className={selectClass}
          value={copyAccountId}
          onChange={(e) => set({ copyAccountId: e.target.value })}
        >
          <option value="">{t("accounts.triage.copyAccountSelf")}</option>
          {copyAccounts.map((a) => (
            <option key={a.id} value={a.id}>{a.name}</option>
          ))}
          {copyAccountGone && <option value={copyAccountId}>{t("accounts.triage.copyAccountGone")}</option>}
        </select>
        <p className="text-xs text-muted-foreground">
          {copyAccount ? t("accounts.triage.copyAccountHintOther", { name: copyAccount.name }) : t("accounts.triage.copyAccountHint")}
        </p>
        {copyAccountGone && (
          <p role="alert" className="flex items-start gap-2 text-sm text-amber-700 dark:text-amber-400">
            <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" aria-hidden />
            {t("accounts.triage.copyAccountGoneHint")}
          </p>
        )}
        {copyAccount && copyFolders && (
          <div className="space-y-1">
            <Button type="button" variant="outline" size="sm" disabled={copyFolders.pending} onClick={copyFolders.load}>
              {copyFolders.pending ? t("common.loading") : t("accounts.triage.loadCopyFolders", { name: copyAccount.name })}
            </Button>
            {copyFolders.error && <p role="alert" className="text-sm text-destructive">{copyFolders.error}</p>}
          </div>
        )}
      </div>

      <div className="space-y-1">
        <Label>{t("accounts.triage.paperless")}</Label>
        <FolderInput
          label={t("accounts.triage.paperless")}
          value={value.paperlessFolder}
          onChange={(paperlessFolder) => set({ paperlessFolder })}
          folders={targetNames}
          placeholder={t("accounts.triage.folderPlaceholder")}
        />
        <p className="text-xs text-muted-foreground">{t("accounts.triage.paperlessHint")}</p>
      </div>

      <div className="space-y-2">
        <Label>{t("accounts.triage.kontor")}</Label>
        <p className="text-xs text-muted-foreground">{t("accounts.triage.kontorHint")}</p>
        {value.kontorFolders.map((target, index) => (
          <div key={target.id ?? `new-${index}`} className="space-y-1">
            <div className="flex items-start gap-2">
              <div className="grid min-w-0 flex-1 gap-2 sm:grid-cols-2">
                <Input
                  value={target.label}
                  onChange={(e) => setTarget(index, { label: e.target.value })}
                  aria-label={t("accounts.triage.targetLabel", { n: index + 1 })}
                  placeholder={t("accounts.triage.labelPlaceholder")}
                  autoComplete="off"
                />
                <FolderInput
                  label={t("accounts.triage.targetFolder", { n: index + 1 })}
                  value={target.folder}
                  onChange={(folder) => setTarget(index, { folder })}
                  folders={targetNames}
                  placeholder={t("accounts.triage.folderPlaceholder")}
                />
              </div>
              <Button
                type="button"
                variant="ghost"
                size="icon"
                aria-label={t("accounts.triage.removeTarget", { n: index + 1 })}
                onClick={() => set({ kontorFolders: value.kontorFolders.filter((_, i) => i !== index) })}
              >
                <Trash2 className="h-4 w-4" />
              </Button>
            </div>
            {labelErrors[index] && <p role="alert" className="text-sm text-destructive">{labelErrors[index]}</p>}
          </div>
        ))}
        <Button
          type="button"
          variant="outline"
          size="sm"
          disabled={value.kontorFolders.length >= MAX_KONTOR_TARGETS}
          onClick={() => set({ kontorFolders: [...value.kontorFolders, { label: "", folder: "" }] })}
        >
          <Plus className="h-4 w-4" />
          {t("accounts.triage.addTarget")}
        </Button>
      </div>

      <div className="space-y-1">
        <Label htmlFor="triage-archive-pattern">{t("accounts.triage.archivePattern")}</Label>
        <Input
          id="triage-archive-pattern"
          value={value.archivePattern}
          onChange={(e) => set({ archivePattern: e.target.value })}
          placeholder={DEFAULT_ARCHIVE_PATTERN}
          autoCapitalize="off"
          autoComplete="off"
        />
        <p className="text-xs text-muted-foreground">{t("accounts.triage.archivePatternHint")}</p>
        {patternError && <p role="alert" className="text-sm text-destructive">{patternError}</p>}
      </div>

      <div className="space-y-1">
        <Label>{t("accounts.triage.trash")}</Label>
        <FolderInput
          label={t("accounts.triage.trash")}
          value={value.trashFolder}
          onChange={(trashFolder) => set({ trashFolder })}
          folders={names}
          placeholder={detectedTrash ?? t("accounts.triage.trashPlaceholder")}
        />
        <p className="text-xs text-muted-foreground">{t("accounts.triage.trashHint")}</p>
      </div>

      <p className="text-xs text-muted-foreground">{t("accounts.triage.backupHint")}</p>
    </fieldset>
  )
}
