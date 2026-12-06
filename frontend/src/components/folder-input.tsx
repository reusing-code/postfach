import { useId } from "react"
import { Input } from "@/components/ui/input"

interface FolderInputProps {
  value: string
  onChange: (value: string) => void
  label: string
  // Folder names offered while typing, from "Load folders"; free text is always allowed.
  folders?: string[]
  placeholder?: string
}

// A folder name field that suggests the loaded folders without limiting the
// input to them: a target may not exist yet, Postfach creates it.
export function FolderInput({ value, onChange, label, folders, placeholder }: FolderInputProps) {
  const listId = useId()
  return (
    <>
      <Input
        value={value}
        onChange={(e) => onChange(e.target.value)}
        aria-label={label}
        placeholder={placeholder}
        autoCapitalize="off"
        autoComplete="off"
        list={folders && folders.length > 0 ? listId : undefined}
      />
      {folders && folders.length > 0 && (
        <datalist id={listId}>
          {folders.map((name) => (
            <option key={name} value={name} aria-label={name} />
          ))}
        </datalist>
      )}
    </>
  )
}
