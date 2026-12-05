import { useState } from "react"
import { useTranslation } from "react-i18next"
import { Pencil, Plus, Trash2 } from "lucide-react"
import { AccountDialog } from "@/components/account-dialog"
import { DeleteConfirmDialog } from "@/components/delete-confirm-dialog"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Card, CardContent } from "@/components/ui/card"
import { Switch } from "@/components/ui/switch"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { useAccounts, useCreateAccount, useDeleteAccount, useUpdateAccount } from "@/hooks/use-accounts"
import { usePageTitle } from "@/hooks/use-page-title"
import type { Account, AccountInput, ImportAccountInput } from "@/types/account"

// toggleInput is the update body that only flips enabled; an IMAP update
// carries the whole account, without the password so it is kept.
function toggleInput(account: Account, enabled: boolean): AccountInput | ImportAccountInput {
  if (account.kind === "import") return { name: account.name, enabled }
  return {
    name: account.name,
    enabled,
    host: account.host,
    port: account.port,
    security: account.security || "tls",
    username: account.username,
    folders: account.folders,
  }
}

export function AccountsPage() {
  const { t } = useTranslation()
  usePageTitle(t("nav.accounts"), t("app.title"))
  const accounts = useAccounts()
  const createAccount = useCreateAccount()
  const updateAccount = useUpdateAccount()
  const deleteAccount = useDeleteAccount()
  const [editing, setEditing] = useState<Account | null>(null)
  const [dialogOpen, setDialogOpen] = useState(false)
  const [deleting, setDeleting] = useState<Account | null>(null)

  function openCreate() {
    setEditing(null)
    setDialogOpen(true)
  }

  function openEdit(account: Account) {
    setEditing(account)
    setDialogOpen(true)
  }

  function submit(input: AccountInput | ImportAccountInput) {
    if (editing) return updateAccount.mutateAsync({ id: editing.id, input })
    return createAccount.mutateAsync(input as AccountInput)
  }

  function setEnabled(account: Account, enabled: boolean) {
    updateAccount.mutate({ id: account.id, input: toggleInput(account, enabled) })
  }

  const items = accounts.data ?? []

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h1 className="text-2xl font-bold">{t("nav.accounts")}</h1>
        <Button onClick={openCreate}>
          <Plus className="h-4 w-4" />
          {t("accounts.create")}
        </Button>
      </div>

      {accounts.isPending && <p className="text-sm text-muted-foreground">{t("common.loading")}</p>}
      {accounts.isError && <p role="alert" className="text-sm text-destructive">{t("common.error")}</p>}
      {accounts.isSuccess && items.length === 0 && (
        <Card>
          <CardContent className="space-y-3 py-6 text-center">
            <p className="text-muted-foreground">{t("accounts.empty")}</p>
            <Button variant="outline" onClick={openCreate}>{t("accounts.create")}</Button>
          </CardContent>
        </Card>
      )}

      {items.length > 0 && (
        <>
          <ul className="space-y-3 md:hidden">
            {items.map((account) => (
              <li key={account.id}>
                <Card className={account.enabled ? "" : "opacity-60"}>
                  <CardContent className="space-y-3">
                    <div className="flex items-start justify-between gap-2">
                      <div className="min-w-0">
                        <AccountName account={account} />
                        <p className="break-all text-sm text-muted-foreground">{account.kind === "import" ? t("accounts.importHint") : account.host}</p>
                      </div>
                      <EnabledSwitch account={account} onChange={setEnabled} />
                    </div>
                    <div className="flex items-center justify-between gap-2">
                      <FolderCount account={account} />
                      <RowActions account={account} onEdit={openEdit} onDelete={setDeleting} />
                    </div>
                  </CardContent>
                </Card>
              </li>
            ))}
          </ul>

          <div className="hidden md:block">
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>{t("accounts.fields.name")}</TableHead>
                  <TableHead>{t("accounts.fields.host")}</TableHead>
                  <TableHead>{t("accounts.folders.title")}</TableHead>
                  <TableHead>{t("accounts.fields.enabled")}</TableHead>
                  <TableHead className="text-right">{t("common.actions")}</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {items.map((account) => (
                  <TableRow key={account.id} className={account.enabled ? "" : "opacity-60"}>
                    <TableCell><AccountName account={account} /></TableCell>
                    <TableCell className="text-muted-foreground">{account.kind === "import" ? "–" : account.host}</TableCell>
                    <TableCell><FolderCount account={account} /></TableCell>
                    <TableCell><EnabledSwitch account={account} onChange={setEnabled} /></TableCell>
                    <TableCell className="text-right"><RowActions account={account} onEdit={openEdit} onDelete={setDeleting} /></TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          </div>
        </>
      )}

      <AccountDialog open={dialogOpen} onOpenChange={setDialogOpen} account={editing} onSubmit={submit} />
      <DeleteConfirmDialog
        open={deleting !== null}
        onOpenChange={(open) => { if (!open) setDeleting(null) }}
        description={t("accounts.deleteConfirm", { name: deleting?.name ?? "" })}
        onConfirm={() => (deleting ? deleteAccount.mutateAsync(deleting.id) : undefined)}
      />
    </div>
  )
}

function AccountName({ account }: { account: Account }) {
  const { t } = useTranslation()
  return (
    <span className="flex flex-wrap items-center gap-2 font-medium">
      <span className="break-all">{account.name}</span>
      {account.kind === "import" && <Badge variant="secondary">{t("accounts.import")}</Badge>}
      {!account.enabled && <Badge variant="outline">{t("accounts.disabled")}</Badge>}
    </span>
  )
}

function FolderCount({ account }: { account: Account }) {
  const { t } = useTranslation()
  if (account.kind === "import") return <span className="text-sm text-muted-foreground">–</span>
  return <span className="text-sm text-muted-foreground">{t("accounts.folderCount", { count: account.folders.length })}</span>
}

function EnabledSwitch({ account, onChange }: { account: Account; onChange: (account: Account, enabled: boolean) => void }) {
  const { t } = useTranslation()
  return (
    <Switch
      checked={account.enabled}
      onCheckedChange={(checked) => onChange(account, checked)}
      aria-label={t("accounts.enabledFor", { name: account.name })}
    />
  )
}

function RowActions({ account, onEdit, onDelete }: { account: Account; onEdit: (a: Account) => void; onDelete: (a: Account) => void }) {
  const { t } = useTranslation()
  return (
    <div className="flex justify-end gap-1">
      <Button variant="ghost" size="icon" onClick={() => onEdit(account)} aria-label={t("accounts.editNamed", { name: account.name })}>
        <Pencil className="h-4 w-4" />
      </Button>
      <Button variant="ghost" size="icon" onClick={() => onDelete(account)} aria-label={t("accounts.deleteNamed", { name: account.name })}>
        <Trash2 className="h-4 w-4" />
      </Button>
    </div>
  )
}
