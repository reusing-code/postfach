import { useMemo, useState } from "react"
import { Link } from "@tanstack/react-router"
import { useTranslation } from "react-i18next"
import { ArrowLeft, Pencil, Plus, Trash2 } from "lucide-react"
import { DeleteConfirmDialog } from "@/components/delete-confirm-dialog"
import { TriageRuleDialog } from "@/components/triage-rule-dialog"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Card, CardContent } from "@/components/ui/card"
import { Switch } from "@/components/ui/switch"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { useAccount, useAccounts } from "@/hooks/use-accounts"
import { usePageTitle } from "@/hooks/use-page-title"
import { useCreateTriageRule, useDeleteTriageRule, useTriageRules, useUpdateTriageRule } from "@/hooks/use-triage"
import { formatDateTime } from "@/lib/format"
import { ruleFormOf, targetsOf } from "@/types/triage"
import type { RuleFormData, TriageRule, TriageRuleInput, TriageTarget } from "@/types/triage"

interface RuleControls {
  rule: TriageRule
  targets: TriageTarget[]
  busy: boolean
  onToggle: (rule: TriageRule) => void
  onEdit: (rule: TriageRule) => void
  onDelete: (rule: TriageRule) => void
}

export function TriageRulesPage({ accountId }: { accountId: string }) {
  const { t } = useTranslation()
  const account = useAccount(accountId)
  const name = account.data?.name ?? ""
  usePageTitle(t("triage.rules.titleOf", { name }), t("app.title"))
  const rules = useTriageRules(accountId)
  const createRule = useCreateTriageRule(accountId)
  const updateRule = useUpdateTriageRule(accountId)
  const deleteRule = useDeleteTriageRule(accountId)
  const accounts = useAccounts()
  const copyAccountId = account.data?.triage?.copyAccountId ?? ""
  const copyAccountGone =
    copyAccountId !== "" && accounts.data !== undefined && !accounts.data.some((a) => a.id === copyAccountId && a.kind === "imap")
  const targets = useMemo(() => targetsOf(account.data?.triage, copyAccountGone), [account.data?.triage, copyAccountGone])

  // The rule being edited, or "new"; null while the dialog is closed.
  const [editing, setEditing] = useState<TriageRule | "new" | null>(null)
  const [deleting, setDeleting] = useState<TriageRule | null>(null)
  const initial = useMemo<RuleFormData | null>(
    () => (editing && editing !== "new" ? ruleFormOf(editing) : null),
    [editing],
  )

  function save(input: TriageRuleInput) {
    if (editing && editing !== "new") return updateRule.mutateAsync({ id: editing.id, input })
    return createRule.mutateAsync(input)
  }

  // A rule is sent whole; keys of targets removed since are dropped, as the
  // server accepts only configured targets.
  function toggle(rule: TriageRule) {
    const form = ruleFormOf(rule)
    updateRule.mutate({
      id: rule.id,
      input: { ...form, copyTo: form.copyTo.filter((k) => targets.some((tgt) => tgt.key === k)), enabled: !rule.enabled },
    })
  }

  const controls = { targets, busy: updateRule.isPending, onToggle: toggle, onEdit: setEditing, onDelete: setDeleting }

  return (
    <div className="space-y-6">
      <div className="space-y-2">
        <Link
          to="/accounts/$accountId/triage"
          params={{ accountId }}
          className="inline-flex items-center gap-1 text-sm text-muted-foreground hover:text-foreground"
        >
          <ArrowLeft className="h-4 w-4" aria-hidden />
          {t("triage.titleOf", { name })}
        </Link>
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h1 className="break-words text-2xl font-bold">{t("triage.rules.titleOf", { name })}</h1>
          <Button onClick={() => setEditing("new")}>
            <Plus className="h-4 w-4" aria-hidden />
            {t("triage.rules.add")}
          </Button>
        </div>
        <p className="text-sm text-muted-foreground">{t("triage.rules.intro")}</p>
      </div>

      {rules.isPending && <p className="text-sm text-muted-foreground">{t("common.loading")}</p>}
      {rules.isError && <p role="alert" className="text-sm text-destructive">{t("common.error")}</p>}
      {rules.data?.length === 0 && (
        <Card>
          <CardContent className="py-6 text-center text-muted-foreground">{t("triage.rules.empty")}</CardContent>
        </Card>
      )}

      {rules.data && rules.data.length > 0 && (
        <>
          <ul className="space-y-3 md:hidden">
            {rules.data.map((rule) => (
              <li key={rule.id}>
                <Card>
                  <CardContent className="space-y-3">
                    <div className="flex items-start justify-between gap-3">
                      <MatchView rule={rule} />
                      <EnabledSwitch rule={rule} {...controls} />
                    </div>
                    <ActionView rule={rule} targets={targets} />
                    <div className="flex items-center justify-between gap-2">
                      <UsageView rule={rule} />
                      <RowActions rule={rule} {...controls} />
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
                  <TableHead>{t("triage.rules.columns.match")}</TableHead>
                  <TableHead>{t("triage.columns.action")}</TableHead>
                  <TableHead>{t("triage.rules.columns.used")}</TableHead>
                  <TableHead>{t("triage.rules.columns.enabled")}</TableHead>
                  <TableHead className="text-right">{t("common.actions")}</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {rules.data.map((rule) => (
                  <TableRow key={rule.id}>
                    <TableCell className="max-w-sm whitespace-normal"><MatchView rule={rule} /></TableCell>
                    <TableCell className="whitespace-normal"><ActionView rule={rule} targets={targets} /></TableCell>
                    <TableCell className="whitespace-normal"><UsageView rule={rule} /></TableCell>
                    <TableCell><EnabledSwitch rule={rule} {...controls} /></TableCell>
                    <TableCell><RowActions rule={rule} {...controls} /></TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          </div>
        </>
      )}

      <TriageRuleDialog
        open={editing !== null}
        onOpenChange={(open) => { if (!open) setEditing(null) }}
        targets={targets}
        initial={initial}
        editing={editing !== "new"}
        onSubmit={save}
      />
      <DeleteConfirmDialog
        open={deleting !== null}
        onOpenChange={(open) => { if (!open) setDeleting(null) }}
        description={t("triage.rules.deleteConfirm", { sender: deleting?.sender ?? "" })}
        onConfirm={() => (deleting ? deleteRule.mutateAsync(deleting.id) : undefined)}
      />
    </div>
  )
}

// The rule's match in one line, for labels.
function matchText(rule: TriageRule): string {
  return rule.subject ? `${rule.sender} – ${rule.subject}` : rule.sender
}

// Senders and subjects are user data: only ever React text.
function MatchView({ rule }: { rule: TriageRule }) {
  const { t } = useTranslation()
  return (
    <div className="min-w-0 space-y-1">
      <p className="flex flex-wrap items-center gap-2">
        <span className="break-words [overflow-wrap:anywhere] font-medium">{rule.sender}</span>
        <Badge variant="outline">{t(`triage.rules.kindShort.${rule.senderKind}`)}</Badge>
      </p>
      <p className="break-words [overflow-wrap:anywhere] text-sm text-muted-foreground">
        {rule.subject ? t("triage.rules.subjectContains", { subject: rule.subject }) : t("triage.rules.anySubject")}
      </p>
    </div>
  )
}

function ActionView({ rule, targets }: { rule: TriageRule; targets: TriageTarget[] }) {
  const { t } = useTranslation()
  const removed = rule.copyTo.filter((k) => !targets.some((tgt) => tgt.key === k)).length
  const labels = targets.filter((tgt) => rule.copyTo.includes(tgt.key)).map((tgt) => tgt.label)
  return (
    <div className="space-y-1 text-sm">
      {labels.length > 0 && <p className="break-words [overflow-wrap:anywhere]">{t("triage.rules.copiesTo", { labels: labels.join(", ") })}</p>}
      <p>{t(`triage.disposition.${rule.disposition}`)}</p>
      {removed > 0 && <Badge variant="destructive">{t("triage.rules.removedTargets", { count: removed })}</Badge>}
    </div>
  )
}

function UsageView({ rule }: { rule: TriageRule }) {
  const { t } = useTranslation()
  return (
    <div className="text-sm text-muted-foreground">
      <p>{t("triage.rules.hits", { count: rule.hits })}</p>
      <p>{rule.lastUsedAt ? t("triage.rules.lastUsed", { date: formatDateTime(rule.lastUsedAt) }) : t("triage.rules.neverUsed")}</p>
    </div>
  )
}

function EnabledSwitch({ rule, busy, onToggle }: RuleControls) {
  const { t } = useTranslation()
  return (
    <Switch
      checked={rule.enabled}
      disabled={busy}
      onCheckedChange={() => onToggle(rule)}
      aria-label={t("triage.rules.enabledFor", { match: matchText(rule) })}
    />
  )
}

function RowActions({ rule, onEdit, onDelete }: RuleControls) {
  const { t } = useTranslation()
  return (
    <div className="flex justify-end gap-1">
      <Button variant="ghost" size="icon" onClick={() => onEdit(rule)} aria-label={t("triage.rules.editFor", { match: matchText(rule) })}>
        <Pencil className="h-4 w-4" />
      </Button>
      <Button variant="ghost" size="icon" onClick={() => onDelete(rule)} aria-label={t("triage.rules.deleteFor", { match: matchText(rule) })}>
        <Trash2 className="h-4 w-4" />
      </Button>
    </div>
  )
}
