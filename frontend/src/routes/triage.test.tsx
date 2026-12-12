import { describe, expect, it } from "vitest"
import { screen, waitFor, within } from "@testing-library/react"
import { TriagePage } from "@/routes/triage"
import { apiError, mockApi } from "@/test/api-mock"
import { renderWithRouter } from "@/test/render"
import type { Account } from "@/types/account"
import type { ApplyResult, Proposal, TriageItem, TriageRun } from "@/types/triage"

const account: Account = {
  id: "acc-1", kind: "imap", name: "Private", enabled: true, host: "imap.example.com", port: 993, security: "tls",
  username: "max@example.com", hasPassword: true, folders: [], createdAt: "", updatedAt: "", lastRun: null,
}

const base = {
  hasAttachments: false, attachments: [], date: "2025-06-02T10:00:00Z", archiveFolder: "archive/2025", source: "llm" as const, copiedBefore: false,
}

const invoice: TriageItem = {
  ...base, uid: 11, from: { name: "Bob", address: "bob@example.com" }, subject: "<b>Invoice</b> 42", hasAttachments: true,
  attachments: [{ name: "invoice.pdf", contentType: "application/pdf" }], copyTo: ["paperless"], disposition: "archive", reason: "invoice",
}
const ad: TriageItem = {
  ...base, uid: 12, from: { name: "", address: "ads@example.com" }, subject: "Big sale", copyTo: [], disposition: "trash", reason: "advertising",
}
const note: TriageItem = {
  ...base, uid: 13, from: { name: "Carol", address: "carol@example.com" }, subject: "Hello", copyTo: [], disposition: "keep", reason: "personal",
}
const ruled: TriageItem = {
  ...base, uid: 14, from: { name: "Shop", address: "orders@shop.example.com" }, subject: "Order shipped", copyTo: ["abc12345"], disposition: "trash",
  reason: "rule", source: "rule", ruleId: "rule-1",
}

const proposal: Proposal = {
  uidValidity: 7, canApply: true, gmail: false,
  targets: [{ key: "paperless", label: "Paperless", folder: "Paperless" }, { key: "abc12345", label: "Kontor", folder: "Kontor" }],
  trashFolder: "Trash", trashInBackup: false,
  destinations: [
    { folder: "Paperless", exists: true }, { folder: "Kontor", exists: false },
    { folder: "Trash", exists: true }, { folder: "archive/2025", exists: false },
  ],
  items: [invoice, ad, note], hasMore: false, nextAfterUid: 0,
}

const emptyCounts = { archive: 0, trash: 0, keep: 0, copies: 0, stale: 0, failed: 0, notApplied: 0 }

function routes(extra: Record<string, unknown> = {}) {
  return { "GET /accounts/acc-1": account, "GET /accounts/acc-1/triage/runs": { items: [] }, "POST /accounts/acc-1/triage": proposal, ...extra }
}

async function analyze(user: ReturnType<typeof renderWithRouter>["user"]) {
  await user.click(await screen.findByRole("button", { name: "Analyze inbox" }))
  await screen.findAllByText("Big sale")
}

describe("TriagePage", () => {
  it("requests nothing from the mailbox before Analyze", async () => {
    const api = mockApi(routes())
    renderWithRouter(<TriagePage accountId="acc-1" />)
    expect(await screen.findByRole("heading", { name: "Inbox triage: Private" })).toBeInTheDocument()
    expect(screen.getByRole("link", { name: "Rules" })).toHaveAttribute("href", "/accounts/acc-1/triage/rules")
    expect(api.callsTo("POST", "/accounts/acc-1/triage")).toHaveLength(0)
    expect(api.calls.filter((c) => c.method === "POST")).toHaveLength(0)
  })

  it("renders a proposal with mail content as plain text", async () => {
    mockApi(routes())
    const { user, container } = renderWithRouter(<TriagePage accountId="acc-1" />)
    await analyze(user)
    expect(screen.getAllByText("<b>Invoice</b> 42").length).toBeGreaterThan(0)
    expect(container.querySelector("b")).toBeNull()
    expect(screen.getAllByText("Bob").length).toBeGreaterThan(0)
    expect(screen.getAllByText("ads@example.com").length).toBeGreaterThan(0)
    expect(screen.getAllByText("invoice.pdf").length).toBeGreaterThan(0)
    expect(screen.getAllByLabelText("Has attachments").length).toBeGreaterThan(0)
    expect(screen.getAllByText("invoice").length).toBeGreaterThan(0)
    expect(screen.getAllByText("advertising").length).toBeGreaterThan(0)
    expect(screen.getByText("2 of 3 mails selected for a change")).toBeInTheDocument()
    expect(container.querySelector("ul.md\\:hidden")).not.toBeNull()
    expect(container.querySelector("div.hidden.md\\:block")).not.toBeNull()
  })

  it("lets the user change a disposition, a copy target and the selection", async () => {
    mockApi(routes())
    const { user } = renderWithRouter(<TriagePage accountId="acc-1" />)
    await analyze(user)

    await user.selectOptions(screen.getAllByLabelText("Action for: Hello")[0], "trash")
    expect(screen.getByText("3 of 3 mails selected for a change")).toBeInTheDocument()
    await user.click(screen.getAllByLabelText("Copy to Kontor: Big sale")[0])
    await user.click(screen.getAllByLabelText("Select the mail from ads@example.com: Big sale")[0])
    expect(screen.getByText("2 of 3 mails selected for a change")).toBeInTheDocument()
    await user.click(screen.getByRole("button", { name: "Select none" }))
    expect(screen.getByText("0 of 3 mails selected for a change")).toBeInTheDocument()
    expect(screen.getByRole("button", { name: "Review and apply" })).toBeDisabled()
    await user.click(screen.getByRole("button", { name: "Select all" }))
    expect(screen.getByText("3 of 3 mails selected for a change")).toBeInTheDocument()
  })

  it("shows whether a rule or the AI made a proposal", async () => {
    mockApi(routes({ "POST /accounts/acc-1/triage": { ...proposal, items: [note, ruled] } }))
    const { user } = renderWithRouter(<TriagePage accountId="acc-1" />)
    await user.click(await screen.findByRole("button", { name: "Analyze inbox" }))
    await screen.findAllByText("Order shipped")
    expect(screen.getAllByText("Rule").length).toBeGreaterThan(0)
    expect(screen.getAllByText("your rule").length).toBeGreaterThan(0)
    expect(screen.getAllByText("AI").length).toBeGreaterThan(0)
  })

  it("makes a rule from a mail with the current choice", async () => {
    const created = {
      id: "rule-2", senderKind: "domain", sender: "example.com", subject: "sale", copyTo: ["abc12345"], disposition: "trash",
      enabled: true, hits: 0, lastUsedAt: null, createdAt: "", updatedAt: "",
    }
    const api = mockApi(routes({ "POST /accounts/acc-1/triage/rules": created }))
    const { user } = renderWithRouter(<TriagePage accountId="acc-1" />)
    await analyze(user)
    await user.click(screen.getAllByLabelText("Copy to Kontor: Big sale")[0])
    await user.click(screen.getAllByRole("button", { name: "Make a rule for ads@example.com: Big sale" })[0])

    const dialog = await screen.findByRole("dialog")
    expect(within(dialog).getByLabelText("Sender")).toHaveValue("ads@example.com")
    expect(within(dialog).getByLabelText("Copy to Kontor")).toBeChecked()
    expect(within(dialog).getByLabelText("Copy to Paperless")).not.toBeChecked()
    expect(within(dialog).getByLabelText("Action")).toHaveValue("trash")

    await user.selectOptions(within(dialog).getByLabelText("Match"), "domain")
    expect(within(dialog).getByLabelText("Sender")).toHaveValue("example.com")
    await user.type(within(dialog).getByLabelText("Subject contains (optional)"), " sale ")
    await user.click(within(dialog).getByRole("button", { name: "Save" }))

    await waitFor(() => expect(api.callsTo("POST", "/accounts/acc-1/triage/rules")).toHaveLength(1))
    expect(api.callsTo("POST", "/accounts/acc-1/triage/rules")[0].body).toEqual({
      senderKind: "domain", sender: "example.com", subject: "sale", copyTo: ["abc12345"], disposition: "trash",
    })
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull())
    expect(api.callsTo("POST", "/accounts/acc-1/triage/apply")).toHaveLength(0)
  })

  it("keeps the rule dialog open when the rule exists", async () => {
    mockApi(routes({ "POST /accounts/acc-1/triage/rules": apiError(409, "exists", "rule_exists") }))
    const { user } = renderWithRouter(<TriagePage accountId="acc-1" />)
    await analyze(user)
    await user.click(screen.getAllByRole("button", { name: "Make a rule for carol@example.com: Hello" })[0])
    const dialog = await screen.findByRole("dialog")
    await user.click(within(dialog).getByRole("button", { name: "Save" }))
    expect(await screen.findByText("A rule with this sender and subject exists already.")).toBeInTheDocument()
    expect(screen.getByRole("dialog")).toBeInTheDocument()
  })

  it("checks the sender of a rule", async () => {
    const api = mockApi(routes())
    const { user } = renderWithRouter(<TriagePage accountId="acc-1" />)
    await analyze(user)
    await user.click(screen.getAllByRole("button", { name: "Make a rule for carol@example.com: Hello" })[0])
    const dialog = await screen.findByRole("dialog")
    await user.clear(within(dialog).getByLabelText("Sender"))
    await user.type(within(dialog).getByLabelText("Sender"), "carol")
    await user.click(within(dialog).getByRole("button", { name: "Save" }))
    expect(await within(dialog).findByText("Enter a mail address such as name@example.com.")).toBeInTheDocument()
    await user.selectOptions(within(dialog).getByLabelText("Match"), "domain")
    await user.click(within(dialog).getByRole("button", { name: "Save" }))
    expect(await within(dialog).findByText("Enter a domain such as example.com.")).toBeInTheDocument()
    expect(api.callsTo("POST", "/accounts/acc-1/triage/rules")).toHaveLength(0)
  })

  it("does not offer Trash without a Trash folder", async () => {
    mockApi(routes({ "POST /accounts/acc-1/triage": { ...proposal, trashFolder: null, items: [note] } }))
    const { user } = renderWithRouter(<TriagePage accountId="acc-1" />)
    await user.click(await screen.findByRole("button", { name: "Analyze inbox" }))
    await screen.findAllByText("Hello")
    expect(within(screen.getAllByLabelText("Action for: Hello")[0]).getByRole("option", { name: "Move to Trash" })).toBeDisabled()
    expect(screen.getByText(/No Trash folder is known/)).toBeInTheDocument()
  })

  it("never combines copies and Trash on Gmail", async () => {
    const copied: TriageItem = { ...note, uid: 15, subject: "Copied before", copiedBefore: true }
    mockApi(routes({ "POST /accounts/acc-1/triage": { ...proposal, gmail: true, items: [invoice, ad, note, copied] } }))
    const { user } = renderWithRouter(<TriagePage accountId="acc-1" />)
    await analyze(user)
    expect(screen.getByText(/This is a Gmail mailbox/)).toBeInTheDocument()

    const trashOf = (subject: string) => within(screen.getAllByLabelText(`Action for: ${subject}`)[0]).getByRole("option", { name: /Move to Trash/ })
    // A copy is ticked: Trash is not offered.
    expect(trashOf("<b>Invoice</b> 42")).toBeDisabled()
    expect(trashOf("<b>Invoice</b> 42")).toHaveTextContent("Move to Trash (not with copies on Gmail)")
    // Copied by an earlier apply: Trash is not offered either.
    expect(trashOf("Copied before")).toBeDisabled()
    // No copies: Trash is offered, and while it is chosen no copy can be ticked.
    expect(trashOf("Hello")).toBeEnabled()
    for (const box of screen.getAllByLabelText("Copy to Paperless: Big sale")) expect(box).toBeDisabled()
    await user.selectOptions(screen.getAllByLabelText("Action for: Big sale")[0], "keep")
    for (const box of screen.getAllByLabelText("Copy to Paperless: Big sale")) expect(box).toBeEnabled()
    await user.click(screen.getAllByLabelText("Copy to Paperless: Big sale")[0])
    expect(trashOf("Big sale")).toBeDisabled()
  })

  it("explains in the rule dialog that copies with Trash become archive on Gmail", async () => {
    mockApi(routes({ "POST /accounts/acc-1/triage": { ...proposal, gmail: true } }))
    const { user } = renderWithRouter(<TriagePage accountId="acc-1" />)
    await analyze(user)
    await user.click(screen.getAllByRole("button", { name: "Make a rule for ads@example.com: Big sale" })[0])
    const dialog = await screen.findByRole("dialog")
    expect(within(dialog).queryByText(/proposed for the archive instead/)).toBeNull()
    await user.click(within(dialog).getByLabelText("Copy to Paperless"))
    expect(within(dialog).getByText(/proposed for the archive instead/)).toBeInTheDocument()
  })

  it("allows copies with Trash on Gmail when they go into a copy mailbox", async () => {
    const copiedHere: TriageItem = { ...note, uid: 15, subject: "Copied here", copiedBefore: true, copiedInMailbox: true }
    const copiedThere: TriageItem = { ...note, uid: 16, subject: "Copied there", copiedBefore: true, copiedInMailbox: false }
    mockApi(routes({
      "POST /accounts/acc-1/triage": {
        ...proposal, gmail: true, copyAccount: { id: "acc-2", name: "Plain IMAP" },
        destinations: [{ folder: "Paperless", exists: false, remote: true }, { folder: "Kontor", exists: false, remote: true }, { folder: "Trash", exists: true }],
        items: [invoice, ad, copiedHere, copiedThere],
      },
    }))
    const { user } = renderWithRouter(<TriagePage accountId="acc-1" />)
    await analyze(user)
    expect(screen.getByText(/Copies go to the folders of the mailbox Plain IMAP/)).toBeInTheDocument()
    expect(screen.queryByText(/This is a Gmail mailbox/)).toBeNull()

    const trashOf = (subject: string) => within(screen.getAllByLabelText(`Action for: ${subject}`)[0]).getByRole("option", { name: /Move to Trash/ })
    expect(trashOf("<b>Invoice</b> 42")).toBeEnabled()
    expect(trashOf("Copied there")).toBeEnabled()
    // A label copy from before the switch still blocks Trash.
    expect(trashOf("Copied here")).toBeDisabled()
    for (const box of screen.getAllByLabelText("Copy to Paperless: Big sale")) expect(box).toBeEnabled()

    await user.selectOptions(screen.getAllByLabelText("Action for: <b>Invoice</b> 42")[0], "trash")
    await user.click(screen.getByRole("button", { name: "Review and apply" }))
    const dialog = await screen.findByRole("alertdialog")
    expect(within(dialog).getByText("Copies go into these folders of Plain IMAP (created there if missing):")).toBeInTheDocument()
    expect(within(dialog).getByText("Paperless")).toBeInTheDocument()
    expect(within(dialog).queryByText("These folders will be created:")).toBeNull()
  })

  it("warns when the copy mailbox no longer exists", async () => {
    mockApi(routes({ "POST /accounts/acc-1/triage": { ...proposal, targets: [], copyAccountMissing: true, items: [note] } }))
    const { user } = renderWithRouter(<TriagePage accountId="acc-1" />)
    await user.click(await screen.findByRole("button", { name: "Analyze inbox" }))
    expect(await screen.findByText(/The mailbox for the copy targets no longer exists/)).toBeInTheDocument()
  })

  it("does not restrict copies and Trash on other servers", async () => {
    mockApi(routes({ "POST /accounts/acc-1/triage": { ...proposal, items: [invoice, ad] } }))
    const { user } = renderWithRouter(<TriagePage accountId="acc-1" />)
    await analyze(user)
    expect(screen.queryByText(/This is a Gmail mailbox/)).toBeNull()
    expect(within(screen.getAllByLabelText("Action for: <b>Invoice</b> 42")[0]).getByRole("option", { name: "Move to Trash" })).toBeEnabled()
    for (const box of screen.getAllByLabelText("Copy to Paperless: Big sale")) expect(box).toBeEnabled()
  })

  it("needs the confirmation before anything is applied, then sends exactly one request", async () => {
    const result: ApplyResult = {
      runId: "r1", state: "succeeded", items: [{ uid: 11, result: "applied" }, { uid: 12, result: "applied" }],
      counts: { ...emptyCounts, archive: 1, trash: 1, copies: 1 },
    }
    const api = mockApi(routes({ "POST /accounts/acc-1/triage/apply": result }))
    const { user } = renderWithRouter(<TriagePage accountId="acc-1" />)
    await analyze(user)

    await user.click(screen.getByRole("button", { name: "Review and apply" }))
    const dialog = await screen.findByRole("alertdialog")
    expect(within(dialog).getByText("Your mailbox will be changed. Moved mail leaves the inbox; delete moves to Trash.")).toBeInTheDocument()
    expect(within(dialog).getByText("1 copied to Paperless")).toBeInTheDocument()
    expect(within(dialog).getByText("1 moved to archive/2025")).toBeInTheDocument()
    expect(within(dialog).getByText("1 moved to Trash (Trash)")).toBeInTheDocument()
    expect(within(dialog).getByText("These folders will be created:")).toBeInTheDocument()
    expect(within(dialog).getByText("archive/2025")).toBeInTheDocument()
    expect(within(dialog).queryByText("Kontor")).toBeNull()
    expect(api.callsTo("POST", "/accounts/acc-1/triage/apply")).toHaveLength(0)

    await user.click(within(dialog).getByRole("button", { name: "Cancel" }))
    expect(api.callsTo("POST", "/accounts/acc-1/triage/apply")).toHaveLength(0)

    await user.click(screen.getByRole("button", { name: "Review and apply" }))
    await user.click(await screen.findByRole("button", { name: "Apply 2 changes" }))
    await waitFor(() => expect(api.callsTo("POST", "/accounts/acc-1/triage/apply")).toHaveLength(1))
    expect(api.callsTo("POST", "/accounts/acc-1/triage/apply")[0].body).toEqual({
      items: [
        { uid: 11, uidValidity: 7, copyTo: ["paperless"], disposition: "archive" },
        { uid: 12, uidValidity: 7, copyTo: [], disposition: "trash" },
      ],
    })
    expect(await screen.findByText("Applied.")).toBeInTheDocument()
    expect(screen.queryAllByText("Big sale")).toHaveLength(0)
    expect(screen.getAllByText("Hello").length).toBeGreaterThan(0)
    expect(screen.getByRole("button", { name: "Analyze again" })).toBeInTheDocument()
  })

  it("shows the preview warning when Trash is part of the backup", async () => {
    mockApi(routes({ "POST /accounts/acc-1/triage": { ...proposal, trashInBackup: true } }))
    const { user } = renderWithRouter(<TriagePage accountId="acc-1" />)
    await analyze(user)
    expect(screen.getByText(/The Trash folder is part of this mailbox's backup/)).toBeInTheDocument()
    await user.click(screen.getByRole("button", { name: "Review and apply" }))
    const dialog = await screen.findByRole("alertdialog")
    expect(within(dialog).getByText(/The Trash folder is part of this mailbox's backup/)).toBeInTheDocument()
  })

  it("lists mails that failed or were skipped with the translated code and keeps failed ones", async () => {
    const result: ApplyResult = {
      runId: "r1", state: "partial",
      items: [{ uid: 11, result: "failed", code: "copy_failed" }, { uid: 12, result: "stale", code: "uid_gone" }],
      counts: { ...emptyCounts, stale: 1, failed: 1 },
    }
    mockApi(routes({ "POST /accounts/acc-1/triage/apply": result }))
    const { user } = renderWithRouter(<TriagePage accountId="acc-1" />)
    await analyze(user)
    await user.click(screen.getByRole("button", { name: "Review and apply" }))
    await user.click(await screen.findByRole("button", { name: "Apply 2 changes" }))
    expect(await screen.findByText("Partly applied.")).toBeInTheDocument()
    expect(screen.getByText("Bob: <b>Invoice</b> 42: failed (the server refused the copy)")).toBeInTheDocument()
    expect(screen.getByText("ads@example.com: Big sale: skipped (the mail is no longer in the inbox)")).toBeInTheDocument()
    expect(screen.getAllByText("<b>Invoice</b> 42").length).toBeGreaterThan(0)
    expect(screen.queryAllByText("Big sale")).toHaveLength(0) // a skipped mail leaves the table
  })

  it("shows suggestions only when the server cannot apply", async () => {
    mockApi(routes({ "POST /accounts/acc-1/triage": { ...proposal, canApply: false } }))
    const { user } = renderWithRouter(<TriagePage accountId="acc-1" />)
    await analyze(user)
    expect(screen.getByText(/supports neither MOVE nor UIDPLUS/)).toBeInTheDocument()
    expect(screen.getByRole("button", { name: "Review and apply" })).toBeDisabled()
  })

  it("tells the user when the AI did not answer", async () => {
    mockApi(routes({ "POST /accounts/acc-1/triage": { ...proposal, llmError: "llm_failed", items: [note] } }))
    const { user } = renderWithRouter(<TriagePage accountId="acc-1" />)
    await user.click(await screen.findByRole("button", { name: "Analyze inbox" }))
    expect(await screen.findByText(/The AI service did not answer/)).toBeInTheDocument()
    expect(screen.getAllByText("Hello").length).toBeGreaterThan(0)
  })

  it("loads the next batch with the cursor and appends it", async () => {
    let call = 0
    const api = mockApi(routes({
      "POST /accounts/acc-1/triage": () => {
        call++
        return call === 1 ? { ...proposal, items: [note], hasMore: true, nextAfterUid: 200 } : { ...proposal, items: [{ ...ad, uid: 201 }], hasMore: false, nextAfterUid: 0 }
      },
    }))
    const { user } = renderWithRouter(<TriagePage accountId="acc-1" />)
    await user.click(await screen.findByRole("button", { name: "Analyze inbox" }))
    await screen.findAllByText("Hello")
    expect(screen.getByText("More mail is waiting in the inbox.")).toBeInTheDocument()
    await user.click(screen.getByRole("button", { name: "Load next 200" }))
    await screen.findAllByText("Big sale")
    const posts = api.callsTo("POST", "/accounts/acc-1/triage")
    expect(posts[0].body).toEqual({})
    expect(posts[1].body).toEqual({ afterUid: 200 })
    expect(screen.getAllByText("Hello").length).toBeGreaterThan(0)
    expect(screen.queryByText("More mail is waiting in the inbox.")).toBeNull()
  })

  it("shows an empty inbox", async () => {
    mockApi(routes({ "POST /accounts/acc-1/triage": { ...proposal, items: [] } }))
    const { user } = renderWithRouter(<TriagePage accountId="acc-1" />)
    await user.click(await screen.findByRole("button", { name: "Analyze inbox" }))
    expect(await screen.findByText("The inbox is empty.")).toBeInTheDocument()
  })

  it("shows refusals inline", async () => {
    mockApi(routes({ "POST /accounts/acc-1/triage": apiError(409, "busy", "backup_running") }))
    const first = renderWithRouter(<TriagePage accountId="acc-1" />)
    await first.user.click(await screen.findByRole("button", { name: "Analyze inbox" }))
    expect(await screen.findByText("A backup of this mailbox is running.")).toBeInTheDocument()
  })

  it("explains rules-only triage without the AI", async () => {
    mockApi(routes({
      "GET /capabilities": { llm: false },
      "POST /accounts/acc-1/triage": { ...proposal, items: [ruled, { ...note, source: "none", reason: "no_rule" }] },
    }))
    const { user } = renderWithRouter(<TriagePage accountId="acc-1" />)
    expect(await screen.findByText(/Your rules propose copies/)).toBeInTheDocument()
    await user.click(screen.getByRole("button", { name: "Analyze inbox" }))
    await screen.findAllByText("Order shipped")
    expect(screen.getAllByText("no rule matched").length).toBeGreaterThan(0)
    expect(screen.queryByText("AI")).toBeNull()
  })

  it("explains AI triage with the capability on", async () => {
    mockApi(routes({ "GET /capabilities": { llm: true } }))
    renderWithRouter(<TriagePage accountId="acc-1" />)
    expect(await screen.findByText(/The AI proposes copies/)).toBeInTheDocument()
  })

  it("shows apply errors inline and keeps the selection", async () => {
    mockApi(routes({ "POST /accounts/acc-1/triage/apply": apiError(409, "no", "apply_unsupported") }))
    const { user } = renderWithRouter(<TriagePage accountId="acc-1" />)
    await analyze(user)
    await user.click(screen.getByRole("button", { name: "Review and apply" }))
    await user.click(await screen.findByRole("button", { name: "Apply 2 changes" }))
    // The dialog closes so the error is visible, and the selection stays.
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull())
    expect(await screen.findByRole("alert")).toHaveTextContent(/supports neither MOVE nor UIDPLUS, so mail cannot be changed safely/)
    expect(screen.getByText("2 of 3 mails selected for a change")).toBeInTheDocument()
    expect(screen.getByRole("button", { name: "Review and apply" })).toBeEnabled()
  })

  it("lists the applied triage runs", async () => {
    const run: TriageRun = {
      id: "r1", state: "partial", errorCode: "connection_lost", startedAt: "2026-12-05T10:00:00Z", finishedAt: "2026-12-05T10:01:00Z",
      counts: { ...emptyCounts, archive: 3, trash: 1, copies: 4, notApplied: 2 },
    }
    mockApi(routes({ "GET /accounts/acc-1/triage/runs": { items: [run] } }))
    renderWithRouter(<TriagePage accountId="acc-1" />)
    expect(await screen.findByText("3 archived, 1 trashed, 4 copies, 2 not applied")).toBeInTheDocument()
    expect(screen.getByText("Partly done")).toBeInTheDocument()
    expect(screen.getByText("Applied triage")).toBeInTheDocument()
  })

  it("shows an empty history", async () => {
    mockApi(routes())
    renderWithRouter(<TriagePage accountId="acc-1" />)
    expect(await screen.findByText("Nothing has been applied yet.")).toBeInTheDocument()
  })
})
