import { z } from "zod/v4"
import type { TriageSettings } from "@/types/account"

export type Disposition = "keep" | "archive" | "trash"

// Where a proposal came from: a rule, the AI, or neither (no rule matched
// and the server has no AI).
export type ProposalSource = "rule" | "llm" | "none"

export interface TriageTarget {
  key: string
  label: string
  folder: string
}

export interface TriageDestination {
  folder: string
  exists: boolean
  // A target folder in the copy mailbox: not checked, created there if missing.
  remote?: boolean
}

export interface TriageItem {
  uid: number
  from: { name: string; address: string }
  subject: string
  date: string
  hasAttachments: boolean
  attachments: { name: string; contentType: string }[]
  copyTo: string[]
  // An earlier apply copied the mail to a target (not offered in copyTo again).
  copiedBefore: boolean
  // One of those earlier copies is in this mailbox, not the copy mailbox.
  copiedInMailbox?: boolean
  disposition: Disposition
  // Where the mail would go when archived; empty when that cannot be resolved.
  archiveFolder: string
  reason: string
  source: ProposalSource
  // The rule that made the proposal (source "rule").
  ruleId?: string
}

export interface Proposal {
  uidValidity: number
  canApply: boolean
  // Gmail (X-GM-EXT-1): a copy is a label of the same mail, and Trash removes
  // every label, so a mail with copies is never moved to Trash.
  gmail: boolean
  // The mailbox whose folders the copy targets are (null: this mailbox).
  // Copies there are independent mails, also on Gmail.
  copyAccount?: { id: string; name: string } | null
  // The configured copy mailbox no longer exists: no targets are offered.
  copyAccountMissing?: boolean
  llmError?: "llm_failed" | "llm_timeout"
  targets: TriageTarget[]
  trashFolder: string | null
  trashInBackup: boolean
  destinations: TriageDestination[]
  items: TriageItem[]
  hasMore: boolean
  nextAfterUid: number
}

export interface ApplyItem {
  uid: number
  uidValidity: number
  copyTo: string[]
  disposition: Disposition
}

export type ItemResultKind = "applied" | "stale" | "failed" | "not_applied"

export interface ItemResult {
  uid: number
  result: ItemResultKind
  code?: string
}

export interface TriageCounts {
  archive: number
  trash: number
  keep: number
  copies: number
  stale: number
  failed: number
  notApplied: number
}

export interface ApplyResult {
  // Missing when nothing was attempted (no run is logged).
  runId?: string
  state: "succeeded" | "partial" | "failed" | "interrupted"
  items: ItemResult[]
  counts: TriageCounts
}

export interface TriageRun {
  id: string
  state: "running" | "succeeded" | "partial" | "failed" | "interrupted"
  errorCode: string
  startedAt: string
  finishedAt: string | null
  counts: TriageCounts
}

// A mail of the proposal with what the user has chosen so far.
export interface TriageRow {
  item: TriageItem
  checked: boolean
  copyTo: string[]
  disposition: Disposition
}

// A mail can only be applied when something is to be done with it: a copy
// or a disposition other than keep.
export function hasChange(row: TriageRow): boolean {
  return row.copyTo.length > 0 || row.disposition !== "keep"
}

// On Gmail, Trash would also remove the mail's copies in the same mailbox
// (labels): it is not offered for a mail with such copies, now or from an
// earlier apply. Copies into a copy mailbox (remote) are independent mails.
export function trashBlocked(row: TriageRow, gmail: boolean, remote = false): boolean {
  return gmail && ((row.copyTo.length > 0 && !remote) || (row.item.copiedInMailbox ?? row.item.copiedBefore))
}

export function toRow(item: TriageItem): TriageRow {
  const row: TriageRow = { item, checked: false, copyTo: item.copyTo, disposition: item.disposition }
  return { ...row, checked: hasChange(row) }
}

export type SenderKind = "address" | "domain"

export interface TriageRule {
  id: string
  senderKind: SenderKind
  sender: string
  subject: string
  copyTo: string[]
  disposition: Disposition
  enabled: boolean
  hits: number
  lastUsedAt: string | null
  createdAt: string
  updatedAt: string
}

// Body of create and update; enabled omitted keeps the current state.
export interface TriageRuleInput {
  senderKind: SenderKind
  sender: string
  subject: string
  copyTo: string[]
  disposition: Disposition
  enabled?: boolean
}

export const MAX_RULE_SUBJECT = 200

// The domain of an address (or the input when it has none), without a
// leading "@".
export function domainOf(sender: string): string {
  const at = sender.lastIndexOf("@")
  return (at >= 0 ? sender.slice(at + 1) : sender).trim()
}

export const ruleFormSchema = z
  .object({
    senderKind: z.enum(["address", "domain"]),
    sender: z.string().trim().min(1, "triage.rules.validation.senderRequired").max(254, "triage.rules.validation.senderTooLong"),
    subject: z.string().trim().max(MAX_RULE_SUBJECT, "triage.rules.validation.subjectTooLong"),
    copyTo: z.array(z.string()),
    disposition: z.enum(["keep", "archive", "trash"]),
  })
  .superRefine((v, ctx) => {
    const sender = v.sender.trim()
    if (v.senderKind === "address") {
      const parts = sender.split("@")
      if (parts.length !== 2 || !parts[0] || !parts[1] || /\s/.test(sender)) {
        ctx.addIssue({ code: "custom", path: ["sender"], message: "triage.rules.validation.addressInvalid" })
      }
      return
    }
    const domain = sender.replace(/^@/, "")
    const labels = domain.split(".")
    if (domain.includes("@") || /\s/.test(domain) || labels.length < 2 || labels.some((l) => l === "")) {
      ctx.addIssue({ code: "custom", path: ["sender"], message: "triage.rules.validation.domainInvalid" })
    }
  })

export type RuleFormData = z.infer<typeof ruleFormSchema>

export function ruleInput(v: RuleFormData): TriageRuleInput {
  const sender = v.sender.trim().toLowerCase()
  return {
    senderKind: v.senderKind,
    sender: v.senderKind === "domain" ? sender.replace(/^@/, "") : sender,
    subject: v.subject.trim(),
    copyTo: v.copyTo,
    disposition: v.disposition,
  }
}

// A rule prefilled from a mail of the proposal and what the user chose for
// it.
export function ruleFromRow(row: TriageRow): RuleFormData {
  return { senderKind: "address", sender: row.item.from.address, subject: "", copyTo: row.copyTo, disposition: row.disposition }
}

export function ruleFormOf(rule: TriageRule): RuleFormData {
  return { senderKind: rule.senderKind, sender: rule.sender, subject: rule.subject, copyTo: rule.copyTo, disposition: rule.disposition }
}

// The copy targets of a mailbox's triage settings, like the server lists
// them: paperless first, then the Kontor targets that have a folder.
// With copyAccountGone (the copy mailbox of the settings no longer exists)
// there are no targets, as on the server.
export function targetsOf(settings?: TriageSettings, copyAccountGone = false): TriageTarget[] {
  if (!settings || copyAccountGone) return []
  const out: TriageTarget[] = []
  if (settings.paperlessFolder) out.push({ key: "paperless", label: "Paperless", folder: settings.paperlessFolder })
  for (const k of settings.kontorFolders) {
    if (k.id && k.folder) out.push({ key: k.id, label: k.label, folder: k.folder })
  }
  return out
}
