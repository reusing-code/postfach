import { z } from "zod/v4"
import type { BackupStatus, Run } from "@/types/run"

export type AccountKind = "imap" | "import"
export type Security = "tls" | "starttls" | "none"

export interface FolderSelection {
  name: string
  includeSubfolders: boolean
}

export interface Account {
  id: string
  kind: AccountKind
  name: string
  enabled: boolean
  host: string
  port: number
  security: Security | ""
  username: string
  hasPassword: boolean
  folders: FolderSelection[]
  createdAt: string
  updatedAt: string
  backup?: BackupStatus
  lastRun: Run | null
}

// Create and update body of an IMAP account. password is only sent when the
// user typed one; without it an update keeps the stored password.
export interface AccountInput {
  name: string
  enabled?: boolean
  host: string
  port: number
  security: Security
  username: string
  password?: string
  folders: FolderSelection[]
}

// Update body of an import account: only name and enabled.
export interface ImportAccountInput {
  name: string
  enabled?: boolean
}

// The connection as entered; accountId lets the server use the stored
// password when none is typed.
export interface ConnectionInput {
  accountId?: string
  host: string
  port: number
  security: Security
  username: string
  password?: string
}

export interface RemoteFolder {
  name: string
  delimiter: string
  specialUse: string[]
  selectable: boolean
  messages?: number
}

export const accountFormSchema = z.object({
  name: z.string().trim().min(1, "accounts.validation.nameRequired").max(100, "accounts.validation.nameTooLong"),
  host: z
    .string()
    .trim()
    .min(1, "accounts.validation.hostRequired")
    .refine((v) => !/[\s/]/.test(v), "accounts.validation.hostInvalid"),
  port: z.number().int("accounts.validation.portInvalid").min(1, "accounts.validation.portInvalid").max(65535, "accounts.validation.portInvalid"),
  security: z.enum(["tls", "starttls", "none"]),
  username: z.string().trim().min(1, "accounts.validation.usernameRequired"),
  password: z.string(),
  enabled: z.boolean(),
  folders: z.array(z.object({ name: z.string(), includeSubfolders: z.boolean() })),
})

export type AccountFormData = z.infer<typeof accountFormSchema>

// An import account only has a name and the enabled flag.
export const importAccountFormSchema = accountFormSchema.pick({ name: true, enabled: true })
