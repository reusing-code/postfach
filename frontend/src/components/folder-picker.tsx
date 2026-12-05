import { useTranslation } from "react-i18next"
import { Badge } from "@/components/ui/badge"
import { Checkbox } from "@/components/ui/checkbox"
import { Switch } from "@/components/ui/switch"
import type { FolderSelection, RemoteFolder } from "@/types/account"

interface FolderPickerProps {
  // The server's folders; undefined until loaded, then only the selection is listed.
  folders?: RemoteFolder[]
  value: FolderSelection[]
  onChange: (value: FolderSelection[]) => void
}

interface Row {
  name: string
  depth: number
  specialUse: string[]
  selectable: boolean
  missing: boolean
  messages?: number
}

function depth(folder: RemoteFolder): number {
  return folder.delimiter ? folder.name.split(folder.delimiter).length - 1 : 0
}

export function FolderPicker({ folders, value, onChange }: FolderPickerProps) {
  const { t } = useTranslation()
  const selected = new Map(value.map((s) => [s.name, s]))
  const known = new Set(folders?.map((f) => f.name))

  const rows: Row[] = [
    ...(folders ?? []).map((f) => ({
      name: f.name,
      depth: depth(f),
      specialUse: f.specialUse,
      selectable: f.selectable,
      missing: false,
      messages: f.messages,
    })),
    ...value
      .filter((s) => !known.has(s.name))
      .map((s) => ({ name: s.name, depth: 0, specialUse: [], selectable: true, missing: folders !== undefined })),
  ]

  function toggle(name: string, checked: boolean) {
    onChange(checked ? [...value, { name, includeSubfolders: false }] : value.filter((s) => s.name !== name))
  }

  function setSubfolders(name: string, includeSubfolders: boolean) {
    onChange(value.map((s) => (s.name === name ? { ...s, includeSubfolders } : s)))
  }

  if (rows.length === 0) {
    return <p className="text-sm text-muted-foreground">{t("accounts.folders.none")}</p>
  }

  return (
    <ul className="max-h-72 divide-y overflow-y-auto rounded-md border" aria-label={t("accounts.folders.title")}>
      {rows.map((row) => {
        const sel = selected.get(row.name)
        const id = `folder-${row.name}`
        return (
          <li key={row.name} className="flex flex-wrap items-center gap-x-3 gap-y-1 px-3 py-2 text-sm">
            <div className="flex min-w-0 flex-1 items-center gap-2" style={{ paddingLeft: `${row.depth * 1}rem` }}>
              <Checkbox
                id={id}
                checked={sel !== undefined}
                onCheckedChange={(checked) => toggle(row.name, checked === true)}
                aria-label={row.name}
              />
              <label htmlFor={id} className={`min-w-0 break-all ${row.selectable ? "" : "text-muted-foreground"}`}>
                {row.name}
              </label>
              {row.specialUse.map((use) => (
                <Badge key={use} variant="secondary">
                  {t(`accounts.folders.special.${use}`, { defaultValue: use })}
                </Badge>
              ))}
              {row.missing && <Badge variant="destructive">{t("accounts.folders.missing")}</Badge>}
              {row.messages !== undefined && <span className="text-xs text-muted-foreground">{row.messages}</span>}
            </div>
            {sel && (
              <label className="flex items-center gap-2 text-xs text-muted-foreground">
                <Switch
                  size="sm"
                  checked={sel.includeSubfolders}
                  onCheckedChange={(checked) => setSubfolders(row.name, checked)}
                  aria-label={t("accounts.folders.includeSubfoldersOf", { name: row.name })}
                />
                {t("accounts.folders.includeSubfolders")}
              </label>
            )}
          </li>
        )
      })}
    </ul>
  )
}
