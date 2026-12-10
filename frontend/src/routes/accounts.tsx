import { useState } from "react"
import { Link } from "@tanstack/react-router"
import { useTranslation } from "react-i18next"
import { DatabaseBackup, Download, History, Inbox, ListFilter, Pencil, Plus, Trash2 } from "lucide-react"
import { AccountDialog } from "@/components/account-dialog"
import { DeleteConfirmDialog } from "@/components/delete-confirm-dialog"
import { RunCounters } from "@/components/run-counters"
import { RunProgress } from "@/components/run-progress"
import { RunStatusBadge } from "@/components/run-status-badge"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Card, CardContent } from "@/components/ui/card"
import { Switch } from "@/components/ui/switch"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { useAccounts, useCreateAccount, useDeleteAccount, useUpdateAccount } from "@/hooks/use-accounts"
import { useCapabilities } from "@/hooks/use-capabilities"
import { useExport } from "@/hooks/use-export"
import { usePageTitle } from "@/hooks/use-page-title"
import { isBusy, useRunFinishedToast, useStartBackup, useStartBackupAll } from "@/hooks/use-runs"
import { formatDateTime } from "@/lib/format"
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

// sortBackupable puts mailboxes a backup can be started for (enabled IMAP)
// first; the sort is stable, so the server's order is kept within each group.
// Busy mailboxes stay put so rows do not jump while a backup runs.
function sortBackupable(accounts: Account[]): Account[] {
  const rank = (a: Account) => (a.kind === "imap" && a.enabled ? 0 : 1)
  return [...accounts].sort((a, b) => rank(a) - rank(b))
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
  const startBackupAll = useStartBackupAll()
  useRunFinishedToast(accounts.data)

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

  const items = sortBackupable(accounts.data ?? [])

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h1 className="text-2xl font-bold">{t("nav.accounts")}</h1>
        <div className="flex flex-wrap gap-2">
          <Button
            variant="outline"
            disabled={startBackupAll.isPending || !items.some((a) => a.kind === "imap" && a.enabled && !isBusy(a))}
            onClick={() => startBackupAll.mutate()}
          >
            <DatabaseBackup className="h-4 w-4" />
            {t("runs.backupAll")}
          </Button>
          <Button onClick={openCreate}>
            <Plus className="h-4 w-4" />
            {t("accounts.create")}
          </Button>
        </div>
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
                    <BackupStatusView account={account} />
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <FolderCount account={account} />
                      <div className="flex items-center gap-1">
                        <BackupButton account={account} />
                        <TriageLink account={account} />
                        <TriageRulesLink account={account} />
                        <RowActions account={account} onEdit={openEdit} onDelete={setDeleting} />
                      </div>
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
                  <TableHead>{t("runs.backup")}</TableHead>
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
                    <TableCell className="max-w-xs whitespace-normal"><BackupStatusView account={account} /></TableCell>
                    <TableCell><EnabledSwitch account={account} onChange={setEnabled} /></TableCell>
                    <TableCell className="text-right">
                      <div className="flex justify-end gap-1">
                        <BackupButton account={account} />
                        <TriageLink account={account} />
                        <TriageRulesLink account={account} />
                        <RowActions account={account} onEdit={openEdit} onDelete={setDeleting} />
                      </div>
                    </TableCell>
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
      <span className="break-words [overflow-wrap:anywhere]">{account.name}</span>
      {account.kind === "import" && <Badge variant="secondary">{t("accounts.import")}</Badge>}
      {!account.enabled && <Badge variant="outline">{t("accounts.disabled")}</Badge>}
    </span>
  )
}

function FolderCount({ account }: { account: Account }) {
  const { t } = useTranslation()
  if (account.kind === "import") return <span className="text-sm text-muted-foreground">–</span>
  if (account.enabled && account.folders.length === 0) {
    return (
      <Badge variant="outline" className="border-amber-500 text-amber-700 dark:text-amber-400 whitespace-normal">
        {t("accounts.noFolders")}
      </Badge>
    )
  }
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

function BackupButton({ account }: { account: Account }) {
  const { t } = useTranslation()
  const startBackup = useStartBackup()
  if (account.kind !== "imap") return null
  return (
    <Button
      variant="outline"
      size="sm"
      disabled={!account.enabled || isBusy(account) || startBackup.isPending}
      onClick={() => startBackup.mutate(account.id)}
      aria-label={t("runs.backupNamed", { name: account.name })}
    >
      <DatabaseBackup className="h-4 w-4" />
      <span className="hidden sm:inline">{t("runs.backupNow")}</span>
    </Button>
  )
}

// TriageLink opens the inbox triage; it exists only while the server has an
// LLM and for enabled IMAP mailboxes with triage settings.
function TriageLink({ account }: { account: Account }) {
  const { t } = useTranslation()
  const capabilities = useCapabilities()
  if (!capabilities.llm || account.kind !== "imap" || !account.enabled || !account.triage) return null
  return (
    <Button variant="outline" size="sm" asChild>
      <Link to="/accounts/$accountId/triage" params={{ accountId: account.id }} aria-label={t("triage.openNamed", { name: account.name })}>
        <Inbox className="h-4 w-4" />
        <span className="hidden sm:inline">{t("triage.open")}</span>
      </Link>
    </Button>
  )
}

// TriageRulesLink opens the triage rules; shown like TriageLink, also for a
// disabled mailbox, whose rules stay editable.
function TriageRulesLink({ account }: { account: Account }) {
  const { t } = useTranslation()
  const capabilities = useCapabilities()
  if (!capabilities.llm || account.kind !== "imap" || !account.triage) return null
  return (
    <Button variant="ghost" size="icon" asChild>
      <Link to="/accounts/$accountId/triage/rules" params={{ accountId: account.id }} aria-label={t("triage.rules.openNamed", { name: account.name })}>
        <ListFilter className="h-4 w-4" />
      </Link>
    </Button>
  )
}

// BackupStatusView shows a running backup's progress, a queued marker, or
// the last run's result with a link to the history.
function BackupStatusView({ account }: { account: Account }) {
  const { t } = useTranslation()
  if (account.kind !== "imap") return null
  const backup = account.backup ?? { state: "idle" }
  if (backup.state === "running" && backup.runId) return <RunProgress runId={backup.runId} />
  if (backup.state === "queued") return <RunStatusBadge state="queued" />
  const run = account.lastRun
  return (
    <div className="space-y-1">
      {run ? (
        <>
          <div className="flex flex-wrap items-center gap-2 text-sm">
            <RunStatusBadge state={run.state} />
            {run.errorCode && <span className="text-destructive">{t(`errors.${run.errorCode}`, { defaultValue: run.errorCode })}</span>}
            <span className="text-muted-foreground">{formatDateTime(run.finishedAt ?? run.startedAt)}</span>
          </div>
          <RunCounters counters={run} />
        </>
      ) : (
        <p className="text-sm text-muted-foreground">{t("runs.never")}</p>
      )}
      <Link
        to="/accounts/$accountId/runs"
        params={{ accountId: account.id }}
        className="inline-flex items-center gap-1 text-sm text-primary underline-offset-4 hover:underline"
      >
        <History className="h-3.5 w-3.5" aria-hidden />
        {t("runs.historyOf", { name: account.name })}
      </Link>
    </div>
  )
}

function RowActions({ account, onEdit, onDelete }: { account: Account; onEdit: (a: Account) => void; onDelete: (a: Account) => void }) {
  const { t } = useTranslation()
  const startExport = useExport()
  return (
    <div className="flex justify-end gap-1">
      <Button
        variant="ghost"
        size="icon"
        disabled={startExport.isPending}
        onClick={() => startExport.mutate(account.id)}
        aria-label={t("export.mailboxNamed", { name: account.name })}
        title={t("export.mailboxNamed", { name: account.name })}
      >
        <Download className="h-4 w-4" />
      </Button>
      <Button variant="ghost" size="icon" onClick={() => onEdit(account)} aria-label={t("accounts.editNamed", { name: account.name })}>
        <Pencil className="h-4 w-4" />
      </Button>
      <Button variant="ghost" size="icon" onClick={() => onDelete(account)} aria-label={t("accounts.deleteNamed", { name: account.name })}>
        <Trash2 className="h-4 w-4" />
      </Button>
    </div>
  )
}
