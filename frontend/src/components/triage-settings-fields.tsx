import { useTranslation } from "react-i18next"
import { Plus, Trash2 } from "lucide-react"
import { FolderInput } from "@/components/folder-input"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { DEFAULT_ARCHIVE_PATTERN, MAX_KONTOR_TARGETS } from "@/types/account"
import type { RemoteFolder, TriageSettings } from "@/types/account"

interface TriageSettingsFieldsProps {
  value: TriageSettings
  onChange: (value: TriageSettings) => void
  // The folders of "Load folders": suggestions, and the detected Trash folder.
  folders?: RemoteFolder[]
  // Messages (already translated) of the label field per target index.
  labelErrors?: (string | undefined)[]
  patternError?: string
}

export function TriageSettingsFields({ value, onChange, folders, labelErrors = [], patternError }: TriageSettingsFieldsProps) {
  const { t } = useTranslation()
  const names = folders?.filter((f) => f.selectable).map((f) => f.name)
  const detectedTrash = folders?.find((f) => f.selectable && f.specialUse.includes("trash"))?.name

  const set = (patch: Partial<TriageSettings>) => onChange({ ...value, ...patch })
  const setTarget = (index: number, patch: Partial<TriageSettings["kontorFolders"][number]>) =>
    set({ kontorFolders: value.kontorFolders.map((tgt, i) => (i === index ? { ...tgt, ...patch } : tgt)) })

  return (
    <fieldset className="space-y-4 rounded-md border p-3">
      <legend className="px-1 text-sm font-medium">{t("accounts.triage.title")}</legend>
      <p className="text-sm text-muted-foreground">{t("accounts.triage.hint")}</p>

      <div className="space-y-1">
        <Label>{t("accounts.triage.paperless")}</Label>
        <FolderInput
          label={t("accounts.triage.paperless")}
          value={value.paperlessFolder}
          onChange={(paperlessFolder) => set({ paperlessFolder })}
          folders={names}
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
                  folders={names}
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
