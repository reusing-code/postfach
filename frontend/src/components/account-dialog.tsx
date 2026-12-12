import { useEffect } from "react"
import { useForm, useWatch, type Resolver } from "react-hook-form"
import { standardSchemaResolver } from "@hookform/resolvers/standard-schema"
import { useTranslation } from "react-i18next"
import { AlertTriangle, CheckCircle2 } from "lucide-react"
import { FolderPicker } from "@/components/folder-picker"
import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Form, FormControl, FormDescription, FormField, FormItem, FormLabel, FormMessage } from "@/components/ui/form"
import { Input } from "@/components/ui/input"
import { TriageSettingsFields } from "@/components/triage-settings-fields"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { Switch } from "@/components/ui/switch"
import { useDialogSubmit } from "@/hooks/use-dialog-submit"
import { useAccounts, useLoadFolders, useTestConnection } from "@/hooks/use-accounts"
import { errorMessage } from "@/lib/error-codes"
import { DEFAULT_ARCHIVE_PATTERN, accountFormSchema, importAccountFormSchema } from "@/types/account"
import type { Account, AccountFormData, AccountInput, ConnectionInput, ImportAccountInput, TriageSettings } from "@/types/account"

interface AccountDialogProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  account?: Account | null
  onSubmit: (input: AccountInput | ImportAccountInput) => Promise<unknown>
}

function defaults(account?: Account | null): AccountFormData {
  return {
    name: account?.name ?? "",
    host: account?.host ?? "",
    port: account?.port || 993,
    security: account?.security || "tls",
    username: account?.username ?? "",
    password: "",
    enabled: account?.enabled ?? true,
    folders: account?.folders ?? [],
    triage: {
      paperlessFolder: account?.triage?.paperlessFolder ?? "",
      kontorFolders: account?.triage?.kontorFolders ?? [],
      archivePattern: account?.triage?.archivePattern || DEFAULT_ARCHIVE_PATTERN,
      trashFolder: account?.triage?.trashFolder ?? "",
      copyAccountId: account?.triage?.copyAccountId ?? "",
    },
  }
}

// The settings as sent: trimmed, without rows the user left empty.
function triageInput(triage: AccountFormData["triage"]): TriageSettings {
  return {
    paperlessFolder: triage.paperlessFolder.trim(),
    kontorFolders: triage.kontorFolders
      .map((k) => ({ ...(k.id ? { id: k.id } : {}), label: k.label.trim(), folder: k.folder.trim() }))
      .filter((k) => k.label !== "" || k.folder !== ""),
    archivePattern: triage.archivePattern.trim(),
    trashFolder: triage.trashFolder.trim(),
    copyAccountId: triage.copyAccountId,
  }
}

// The connection of a stored mailbox: "Load folders" of the copy mailbox
// uses its stored password.
function storedConnection(account: Account): ConnectionInput {
  return { accountId: account.id, host: account.host, port: account.port, security: account.security || "tls", username: account.username }
}

// The server only reuses the stored password for the stored connection.
function connectionChanged(account: Account, v: Pick<AccountFormData, "host" | "port" | "security" | "username">): boolean {
  return (
    account.host.toLowerCase() !== v.host.trim().toLowerCase() ||
    account.port !== v.port ||
    account.security !== v.security ||
    account.username !== v.username.trim()
  )
}

export function AccountDialog({ open, onOpenChange, account, onSubmit }: AccountDialogProps) {
  const { t } = useTranslation()
  const isImport = account?.kind === "import"
  const form = useForm<AccountFormData>({
    resolver: standardSchemaResolver(isImport ? importAccountFormSchema : accountFormSchema) as Resolver<AccountFormData>,
    defaultValues: defaults(account),
  })
  const testConnection = useTestConnection()
  const folders = useLoadFolders()
  const copyFolders = useLoadFolders()
  const accounts = useAccounts()
  const { reset: resetTest } = testConnection
  const { reset: resetFolders } = folders
  const { reset: resetCopyFolders } = copyFolders

  useEffect(() => {
    if (open) {
      form.reset(defaults(account))
      resetTest()
      resetFolders()
      resetCopyFolders()
    }
  }, [open, account, form, resetTest, resetFolders, resetCopyFolders])

  const [security, copyAccountId] = useWatch({ control: form.control, name: ["security", "triage.copyAccountId"] })
  // Folders loaded for one copy mailbox are no suggestions for another.
  useEffect(() => {
    resetCopyFolders()
  }, [copyAccountId, resetCopyFolders])
  const copyCandidates = (accounts.data ?? []).filter((a) => a.kind === "imap" && a.id !== account?.id)
  const copyAccount = copyCandidates.find((a) => a.id === copyAccountId)
  const handleSubmit = useDialogSubmit(onSubmit, onOpenChange)

  // The password is only sent when typed; an edit without one keeps the stored password.
  function submit({ password, triage, ...values }: AccountFormData) {
    if (isImport) {
      return handleSubmit({ name: values.name, enabled: values.enabled })
    }
    if (!account && !password) {
      form.setError("password", { message: "accounts.validation.passwordRequired" })
      return
    }
    if (account && !password && connectionChanged(account, values)) {
      form.setError("password", { message: "accounts.validation.passwordRequiredForChange" })
      return
    }
    // Triage settings belong to the stored connection: after a change the
    // server resets them, so they are only sent while the connection stays.
    const withTriage = !account || !connectionChanged(account, values)
    return handleSubmit({
      ...values,
      ...(password ? { password } : {}),
      ...(withTriage ? { triage: triageInput(triage) } : {}),
    })
  }

  function connection(): ConnectionInput {
    const { host, port, security, username, password } = form.getValues()
    return {
      host: host.trim(),
      port,
      security,
      username: username.trim(),
      ...(password ? { password } : {}),
      ...(account ? { accountId: account.id } : {}),
    }
  }

  const translatedMessage = (message?: string) => (message ? t(message) : undefined)

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="max-h-[90vh] overflow-y-auto sm:max-w-xl">
        <DialogHeader>
          <DialogTitle>{account ? t("accounts.edit") : t("accounts.create")}</DialogTitle>
          {!isImport && <DialogDescription>{t("accounts.gmailHint")}</DialogDescription>}
        </DialogHeader>
        <Form {...form}>
          <form className="space-y-4" onSubmit={form.handleSubmit(submit)} noValidate>
            <FormField control={form.control} name="name" render={({ field, fieldState }) => (
              <FormItem>
                <FormLabel>{t("accounts.fields.name")}</FormLabel>
                <FormControl><Input {...field} /></FormControl>
                <FieldError message={translatedMessage(fieldState.error?.message)} />
              </FormItem>
            )} />
            {!isImport && (
              <>
                <div className="grid gap-4 sm:grid-cols-[1fr_7rem]">
                  <FormField control={form.control} name="host" render={({ field, fieldState }) => (
                    <FormItem>
                      <FormLabel>{t("accounts.fields.host")}</FormLabel>
                      <FormControl><Input placeholder="imap.example.com" autoCapitalize="off" {...field} /></FormControl>
                      <FieldError message={translatedMessage(fieldState.error?.message)} />
                    </FormItem>
                  )} />
                  <FormField control={form.control} name="port" render={({ field, fieldState }) => (
                    <FormItem>
                      <FormLabel>{t("accounts.fields.port")}</FormLabel>
                      <FormControl>
                        <Input type="number" inputMode="numeric" value={field.value} onChange={(e) => field.onChange(Number(e.target.value))} />
                      </FormControl>
                      <FieldError message={translatedMessage(fieldState.error?.message)} />
                    </FormItem>
                  )} />
                </div>
                <FormField control={form.control} name="security" render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t("accounts.fields.security")}</FormLabel>
                    <Select value={field.value} onValueChange={field.onChange}>
                      <FormControl>
                        <SelectTrigger className="w-full"><SelectValue /></SelectTrigger>
                      </FormControl>
                      <SelectContent>
                        <SelectItem value="tls">{t("accounts.security.tls")}</SelectItem>
                        <SelectItem value="starttls">{t("accounts.security.starttls")}</SelectItem>
                        <SelectItem value="none">{t("accounts.security.none")}</SelectItem>
                      </SelectContent>
                    </Select>
                    {security === "none" && (
                      <p role="alert" className="flex items-start gap-2 text-sm text-destructive">
                        <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" />
                        {t("accounts.security.noneWarning")}
                      </p>
                    )}
                  </FormItem>
                )} />
                <FormField control={form.control} name="username" render={({ field, fieldState }) => (
                  <FormItem>
                    <FormLabel>{t("accounts.fields.username")}</FormLabel>
                    <FormControl><Input autoComplete="off" autoCapitalize="off" {...field} /></FormControl>
                    <FieldError message={translatedMessage(fieldState.error?.message)} />
                  </FormItem>
                )} />
                <FormField control={form.control} name="password" render={({ field, fieldState }) => (
                  <FormItem>
                    <FormLabel>{t("accounts.fields.password")}</FormLabel>
                    <FormControl>
                      <Input
                        type="password"
                        autoComplete="new-password"
                        placeholder={account ? t("accounts.fields.passwordUnchanged") : ""}
                        {...field}
                      />
                    </FormControl>
                    <FieldError message={translatedMessage(fieldState.error?.message)} />
                  </FormItem>
                )} />
                <div className="flex flex-wrap items-center gap-2">
                  <Button type="button" variant="outline" disabled={testConnection.isPending} onClick={() => testConnection.mutate(connection())}>
                    {t("accounts.testConnection")}
                  </Button>
                  <Button type="button" variant="outline" disabled={folders.isPending} onClick={() => folders.mutate(connection())}>
                    {folders.isPending ? t("common.loading") : t("accounts.loadFolders")}
                  </Button>
                </div>
                {testConnection.isSuccess && (
                  <output className="flex items-center gap-2 text-sm text-green-700 dark:text-green-500">
                    <CheckCircle2 className="h-4 w-4" />
                    {t("accounts.connectionOk")}
                  </output>
                )}
                {testConnection.isError && <p role="alert" className="text-sm text-destructive">{errorMessage(testConnection.error)}</p>}
                {folders.isError && <p role="alert" className="text-sm text-destructive">{errorMessage(folders.error)}</p>}
                <FormField control={form.control} name="folders" render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t("accounts.folders.title")}</FormLabel>
                    <FormDescription>{t("accounts.folders.hint")}</FormDescription>
                    <FolderPicker folders={folders.data} value={field.value} onChange={field.onChange} />
                  </FormItem>
                )} />
              </>
            )}
            {!isImport && (
              <FormField control={form.control} name="triage" render={({ field, fieldState }) => {
                const errors = fieldState.error as { kontorFolders?: { label?: { message?: string } }[]; archivePattern?: { message?: string } } | undefined
                return (
                  <TriageSettingsFields
                    value={field.value}
                    onChange={field.onChange}
                    folders={folders.data}
                    copyAccounts={copyCandidates.map((a) => ({ id: a.id, name: a.name }))}
                    copyFolders={copyAccount && {
                      folders: copyFolders.data,
                      load: () => copyFolders.mutate(storedConnection(copyAccount)),
                      pending: copyFolders.isPending,
                      error: copyFolders.isError ? errorMessage(copyFolders.error) : undefined,
                    }}
                    labelErrors={(errors?.kontorFolders ?? []).map((e) => translatedMessage(e?.label?.message))}
                    patternError={translatedMessage(errors?.archivePattern?.message)}
                  />
                )
              }} />
            )}
            <FormField control={form.control} name="enabled" render={({ field }) => (
              <FormItem className="flex items-center justify-between gap-4">
                <FormLabel>{t("accounts.fields.enabled")}</FormLabel>
                <FormControl><Switch checked={field.value} onCheckedChange={field.onChange} /></FormControl>
                <FormMessage />
              </FormItem>
            )} />
            <DialogFooter>
              <Button type="button" variant="outline" onClick={() => onOpenChange(false)}>{t("common.cancel")}</Button>
              <Button type="submit" disabled={form.formState.isSubmitting}>{t("common.save")}</Button>
            </DialogFooter>
          </form>
        </Form>
      </DialogContent>
    </Dialog>
  )
}

function FieldError({ message }: { message?: string }) {
  if (!message) return null
  return <p role="alert" className="text-sm text-destructive">{message}</p>
}
