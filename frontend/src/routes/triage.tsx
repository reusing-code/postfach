import { useState } from "react"
import { Link } from "@tanstack/react-router"
import { useTranslation } from "react-i18next"
import { AlertTriangle, ArrowLeft, Info, Loader2, Wand2 } from "lucide-react"
import { toast } from "sonner"
import { TriagePreviewDialog } from "@/components/triage-preview-dialog"
import { TriageRuleDialog } from "@/components/triage-rule-dialog"
import { CountsText, TriageRuns } from "@/components/triage-runs"
import { TriageTable } from "@/components/triage-table"
import { Button } from "@/components/ui/button"
import { Card, CardContent } from "@/components/ui/card"
import { useAccount } from "@/hooks/use-accounts"
import { useCapabilities } from "@/hooks/use-capabilities"
import { usePageTitle } from "@/hooks/use-page-title"
import { useApply, useCreateTriageRule, usePropose } from "@/hooks/use-triage"
import { errorMessage } from "@/lib/error-codes"
import { hasChange, ruleFromRow, toRow } from "@/types/triage"
import type { ApplyResult, Proposal, RuleFormData, TriageDestination, TriageRow, TriageRuleInput } from "@/types/triage"

// The server proposes at most this many mails per analysis.
const BATCH = 200

type View = Omit<Proposal, "items">

function mergeDestinations(a: TriageDestination[], b: TriageDestination[]): TriageDestination[] {
  const key = (d: TriageDestination) => `${d.remote ? "remote" : "local"}:${d.folder}`
  const known = new Map(a.map((d) => [key(d), d]))
  for (const d of b) known.set(key(d), d)
  return [...known.values()]
}

interface Outcome {
  result: ApplyResult
  // The mails of the apply, to name the ones that did not go through.
  rows: TriageRow[]
}

export function TriagePage({ accountId }: { accountId: string }) {
  const { t } = useTranslation()
  const account = useAccount(accountId)
  const name = account.data?.name ?? ""
  usePageTitle(t("triage.titleOf", { name }), t("app.title"))
  // Without the AI, triage applies the rules only.
  const { llm } = useCapabilities()
  const propose = usePropose(accountId)
  const apply = useApply(accountId)
  const [view, setView] = useState<View | null>(null)
  const [rows, setRows] = useState<TriageRow[]>([])
  const [outcome, setOutcome] = useState<Outcome | null>(null)
  const [previewOpen, setPreviewOpen] = useState(false)
  const createRule = useCreateTriageRule(accountId)
  const [ruleDraft, setRuleDraft] = useState<RuleFormData | null>(null)

  async function saveRule(input: TriageRuleInput) {
    await createRule.mutateAsync(input)
    toast.success(t("triage.rules.created"))
  }

  // Analyze reads the inbox (read-only) and asks the AI; more continues
  // behind the last mail of the previous answer.
  async function analyze(more: boolean) {
    try {
      const { items, ...meta } = await propose.mutateAsync(more && view ? view.nextAfterUid : undefined)
      const continues = more && view !== null && view.uidValidity === meta.uidValidity
      setRows(continues ? [...rows, ...items.map(toRow)] : items.map(toRow))
      setView(continues && view ? { ...meta, destinations: mergeDestinations(view.destinations, meta.destinations) } : meta)
      if (!continues) setOutcome(null)
    } catch {
      // shown inline below
    }
  }

  function change(uid: number, patch: Partial<TriageRow>) {
    // Choosing something for a mail selects it for the apply.
    const selects = "copyTo" in patch || "disposition" in patch ? { checked: true } : {}
    setRows((current) => current.map((r) => (r.item.uid === uid ? { ...r, ...patch, ...selects } : r)))
  }

  const applicable = rows.filter((r) => r.checked && hasChange(r))

  async function confirm() {
    if (!view) return
    const sent = applicable
    const result = await apply.mutateAsync(
      sent.map((r) => ({ uid: r.item.uid, uidValidity: view.uidValidity, copyTo: r.copyTo, disposition: r.disposition })),
    )
    const byUid = new Map(result.items.map((i) => [i.uid, i.result]))
    setOutcome({ result, rows: sent })
    setRows((current) =>
      current
        .filter((r) => !["applied", "stale"].includes(byUid.get(r.item.uid) ?? ""))
        .map((r) => (byUid.has(r.item.uid) ? { ...r, checked: false } : r)),
    )
  }

  const error = propose.error ?? apply.error
  const busy = propose.isPending || apply.isPending

  return (
    <div className="space-y-6">
      <div className="space-y-2">
        <Link to="/accounts" className="inline-flex items-center gap-1 text-sm text-muted-foreground hover:text-foreground">
          <ArrowLeft className="h-4 w-4" aria-hidden />
          {t("nav.accounts")}
        </Link>
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h1 className="break-words text-2xl font-bold">{t("triage.titleOf", { name })}</h1>
          <div className="flex flex-wrap gap-x-4 gap-y-1">
            <Link
              to="/accounts/$accountId/triage/rules"
              params={{ accountId }}
              className="text-sm text-primary underline-offset-4 hover:underline"
            >
              {t("triage.rules.link")}
            </Link>
            <a href="#history" className="text-sm text-primary underline-offset-4 hover:underline">{t("triage.showHistory")}</a>
          </div>
        </div>
        <p className="text-sm text-muted-foreground">{llm ? t("triage.intro") : t("triage.introRules")}</p>
      </div>

      <div className="flex flex-wrap items-center gap-2">
        <Button onClick={() => void analyze(false)} disabled={busy}>
          {propose.isPending && !propose.variables ? <Loader2 className="h-4 w-4 animate-spin" aria-hidden /> : <Wand2 className="h-4 w-4" aria-hidden />}
          {view ? t("triage.analyzeAgain") : t("triage.analyze")}
        </Button>
        {propose.isPending && <output className="text-sm text-muted-foreground">{llm ? t("triage.analyzing") : t("triage.analyzingRules")}</output>}
      </div>

      {error && <p role="alert" className="text-sm text-destructive">{errorMessage(error)}</p>}

      {view?.llmError && (
        <p role="alert" className="flex items-start gap-2 text-sm text-destructive">
          <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" aria-hidden />
          {t(`triage.llmError.${view.llmError}`)}
        </p>
      )}
      {view && !view.canApply && (
        <p role="note" className="flex items-start gap-2 text-sm text-amber-700 dark:text-amber-400">
          <Info className="mt-0.5 h-4 w-4 shrink-0" aria-hidden />
          {t("triage.cannotApply")}
        </p>
      )}
      {view?.trashInBackup && (
        <p role="alert" className="flex items-start gap-2 text-sm text-amber-700 dark:text-amber-400">
          <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" aria-hidden />
          {t("triage.trashInBackup")}
        </p>
      )}
      {view?.copyAccount && (
        <p role="note" className="flex items-start gap-2 text-sm text-muted-foreground">
          <Info className="mt-0.5 h-4 w-4 shrink-0" aria-hidden />
          {t("triage.copyAccount", { name: view.copyAccount.name })}
        </p>
      )}
      {view?.copyAccountMissing && (
        <p role="alert" className="flex items-start gap-2 text-sm text-amber-700 dark:text-amber-400">
          <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" aria-hidden />
          {t("triage.copyAccountMissing")}
        </p>
      )}
      {view?.gmail && !view.copyAccount && (
        <p role="note" className="flex items-start gap-2 text-sm text-muted-foreground">
          <Info className="mt-0.5 h-4 w-4 shrink-0" aria-hidden />
          {t("triage.gmail")}
        </p>
      )}
      {view && view.trashFolder === null && (
        <p role="note" className="flex items-start gap-2 text-sm text-muted-foreground">
          <Info className="mt-0.5 h-4 w-4 shrink-0" aria-hidden />
          {t("triage.noTrash")}
        </p>
      )}

      {outcome && <OutcomeView outcome={outcome} />}

      {view && rows.length === 0 && !view.hasMore && (
        <Card>
          <CardContent className="py-6 text-center text-muted-foreground">{t("triage.empty")}</CardContent>
        </Card>
      )}

      {view && rows.length > 0 && (
        <div className="space-y-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <p className="text-sm text-muted-foreground">{t("triage.selected", { count: applicable.length, total: rows.length })}</p>
            <div className="flex flex-wrap gap-2">
              <Button variant="outline" size="sm" onClick={() => setRows(rows.map((r) => ({ ...r, checked: true })))}>
                {t("triage.selectAll")}
              </Button>
              <Button variant="outline" size="sm" onClick={() => setRows(rows.map((r) => ({ ...r, checked: false })))}>
                {t("triage.selectNone")}
              </Button>
              <Button size="sm" disabled={applicable.length === 0 || !view.canApply || busy} onClick={() => setPreviewOpen(true)}>
                {t("triage.review")}
              </Button>
            </div>
          </div>
          <TriageTable
            rows={rows}
            targets={view.targets}
            trashFolder={view.trashFolder}
            gmail={view.gmail}
            remoteCopies={!!view.copyAccount}
            onChange={change}
            onMakeRule={(row) => setRuleDraft(ruleFromRow(row))}
            disabled={busy}
          />
        </div>
      )}

      {view?.hasMore && (
        <div className="flex flex-wrap items-center gap-3">
          <p className="text-sm text-muted-foreground">{t("triage.hasMore")}</p>
          <Button variant="outline" size="sm" disabled={busy} onClick={() => void analyze(true)}>
            {t("triage.loadNext", { count: BATCH })}
          </Button>
        </div>
      )}

      {view && (
        <TriagePreviewDialog
          open={previewOpen}
          onOpenChange={setPreviewOpen}
          rows={applicable}
          targets={view.targets}
          trashFolder={view.trashFolder}
          trashInBackup={view.trashInBackup}
          destinations={view.destinations}
          copyAccountName={view.copyAccount?.name}
          onConfirm={confirm}
        />
      )}

      {view && (
        <TriageRuleDialog
          open={ruleDraft !== null}
          onOpenChange={(open) => { if (!open) setRuleDraft(null) }}
          targets={view.targets}
          gmail={view.gmail && !view.copyAccount}
          initial={ruleDraft}
          onSubmit={saveRule}
        />
      )}

      <TriageRuns accountId={accountId} />
    </div>
  )
}

function OutcomeView({ outcome }: { outcome: Outcome }) {
  const { t } = useTranslation()
  const { result, rows } = outcome
  const problems = result.items.filter((i) => i.result !== "applied")
  return (
    <Card>
      <CardContent className="space-y-2">
        <h2 className="text-lg font-semibold">{t(`triage.outcome.${result.state}`)}</h2>
        <CountsText counts={result.counts} />
        {problems.length > 0 && (
          <ul className="space-y-1 text-sm">
            {problems.map((p) => {
              const row = rows.find((r) => r.item.uid === p.uid)
              const who = row ? row.item.from.name || row.item.from.address : String(p.uid)
              return (
                <li key={p.uid} className="break-words [overflow-wrap:anywhere]">
                  {t("triage.problem", {
                    sender: who,
                    subject: row?.item.subject ?? "",
                    result: t(`triage.resultKind.${p.result}`),
                    code: t(`triage.code.${p.code ?? "none"}`, { defaultValue: p.code ?? "" }),
                  })}
                </li>
              )
            })}
          </ul>
        )}
      </CardContent>
    </Card>
  )
}
