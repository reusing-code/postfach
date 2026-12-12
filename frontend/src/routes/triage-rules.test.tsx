import { describe, expect, it } from "vitest"
import { screen, waitFor, within } from "@testing-library/react"
import { TriageRulesPage } from "@/routes/triage-rules"
import { mockApi } from "@/test/api-mock"
import { renderWithRouter } from "@/test/render"
import type { Account } from "@/types/account"
import type { TriageRule } from "@/types/triage"

const account: Account = {
  id: "acc-1", kind: "imap", name: "Private", enabled: true, host: "imap.example.com", port: 993, security: "tls",
  username: "max@example.com", hasPassword: true, folders: [], createdAt: "", updatedAt: "", lastRun: null,
  triage: {
    paperlessFolder: "Paperless", kontorFolders: [{ id: "abc12345", label: "Kontor", folder: "Kontor" }],
    archivePattern: "archive/{year}", trashFolder: "",
  },
}

const shop: TriageRule = {
  id: "r1", senderKind: "domain", sender: "shop.example.com", subject: "<b>Invoice</b>", copyTo: ["paperless", "gone0000"],
  disposition: "archive", enabled: true, hits: 3, lastUsedAt: "2026-12-09T10:00:00Z", createdAt: "", updatedAt: "",
}
const bank: TriageRule = {
  id: "r2", senderKind: "address", sender: "noreply@bank.example", subject: "", copyTo: [], disposition: "keep",
  enabled: false, hits: 0, lastUsedAt: null, createdAt: "", updatedAt: "",
}

function routes(extra: Record<string, unknown> = {}) {
  return { "GET /accounts/acc-1": account, "GET /accounts/acc-1/triage/rules": { items: [shop, bank] }, ...extra }
}

describe("TriageRulesPage", () => {
  it("lists the rules as plain text with their action and use", async () => {
    mockApi(routes())
    const { container } = renderWithRouter(<TriageRulesPage accountId="acc-1" />)
    expect(await screen.findByRole("heading", { name: "Triage rules: Private" })).toBeInTheDocument()
    expect((await screen.findAllByText("shop.example.com")).length).toBeGreaterThan(0)
    expect(screen.getAllByText("Subject contains \"<b>Invoice</b>\"").length).toBeGreaterThan(0)
    expect(container.querySelector("b")).toBeNull()
    expect(screen.getAllByText("Copy to Paperless").length).toBeGreaterThan(0)
    expect(screen.getAllByText("1 copy target no longer exists").length).toBeGreaterThan(0)
    expect(screen.getAllByText("Matched 3 mails").length).toBeGreaterThan(0)
    expect(screen.getAllByText("Any subject").length).toBeGreaterThan(0)
    expect(screen.getAllByText("not used yet").length).toBeGreaterThan(0)
    expect(screen.getAllByLabelText("Rule enabled: noreply@bank.example")[0]).not.toBeChecked()
    expect(container.querySelector("ul.md\\:hidden")).not.toBeNull()
    expect(container.querySelector("div.hidden.md\\:block")).not.toBeNull()
  })

  it("counts the targets of a deleted copy mailbox as removed", async () => {
    const withCopy: Account = { ...account, triage: { ...account.triage!, copyAccountId: "acc-9" } }
    const plain: Account = { ...account, id: "acc-9", name: "Plain IMAP" }
    mockApi(routes({ "GET /accounts/acc-1": withCopy, "GET /accounts": { items: [withCopy] } }))
    renderWithRouter(<TriageRulesPage accountId="acc-1" />)
    expect((await screen.findAllByText("2 copy targets no longer exist")).length).toBeGreaterThan(0)

    mockApi(routes({ "GET /accounts/acc-1": withCopy, "GET /accounts": { items: [withCopy, plain] } }))
    renderWithRouter(<TriageRulesPage accountId="acc-1" />)
    expect((await screen.findAllByText("1 copy target no longer exists")).length).toBeGreaterThan(0)
  })

  it("shows an empty state", async () => {
    mockApi(routes({ "GET /accounts/acc-1/triage/rules": { items: [] } }))
    renderWithRouter(<TriageRulesPage accountId="acc-1" />)
    expect(await screen.findByText(/No rules yet/)).toBeInTheDocument()
  })

  it("toggles a rule with the whole rule and without removed targets", async () => {
    const api = mockApi(routes({ "PUT /accounts/acc-1/triage/rules/r1": { ...shop, enabled: false } }))
    const { user } = renderWithRouter(<TriageRulesPage accountId="acc-1" />)
    await user.click((await screen.findAllByLabelText("Rule enabled: shop.example.com – <b>Invoice</b>"))[0])
    await waitFor(() => expect(api.callsTo("PUT", "/accounts/acc-1/triage/rules/r1")).toHaveLength(1))
    expect(api.callsTo("PUT", "/accounts/acc-1/triage/rules/r1")[0].body).toEqual({
      senderKind: "domain", sender: "shop.example.com", subject: "<b>Invoice</b>", copyTo: ["paperless"], disposition: "archive", enabled: false,
    })
  })

  it("edits a rule", async () => {
    const api = mockApi(routes({ "PUT /accounts/acc-1/triage/rules/r2": bank }))
    const { user } = renderWithRouter(<TriageRulesPage accountId="acc-1" />)
    await user.click((await screen.findAllByRole("button", { name: "Edit the rule for noreply@bank.example" }))[0])
    const dialog = await screen.findByRole("dialog")
    expect(within(dialog).getByRole("heading", { name: "Edit triage rule" })).toBeInTheDocument()
    expect(within(dialog).getByLabelText("Sender")).toHaveValue("noreply@bank.example")
    await user.click(within(dialog).getByLabelText("Copy to Kontor"))
    await user.click(within(dialog).getByRole("button", { name: "Save" }))
    await waitFor(() => expect(api.callsTo("PUT", "/accounts/acc-1/triage/rules/r2")).toHaveLength(1))
    expect(api.callsTo("PUT", "/accounts/acc-1/triage/rules/r2")[0].body).toEqual({
      senderKind: "address", sender: "noreply@bank.example", subject: "", copyTo: ["abc12345"], disposition: "keep",
    })
  })

  it("adds a rule from scratch", async () => {
    const api = mockApi(routes({ "POST /accounts/acc-1/triage/rules": bank }))
    const { user } = renderWithRouter(<TriageRulesPage accountId="acc-1" />)
    await user.click(await screen.findByRole("button", { name: "New rule" }))
    const dialog = await screen.findByRole("dialog")
    await user.selectOptions(within(dialog).getByLabelText("Match"), "domain")
    await user.type(within(dialog).getByLabelText("Sender"), "@News.Example.org")
    await user.selectOptions(within(dialog).getByLabelText("Action"), "trash")
    await user.click(within(dialog).getByRole("button", { name: "Save" }))
    await waitFor(() => expect(api.callsTo("POST", "/accounts/acc-1/triage/rules")).toHaveLength(1))
    expect(api.callsTo("POST", "/accounts/acc-1/triage/rules")[0].body).toEqual({
      senderKind: "domain", sender: "news.example.org", subject: "", copyTo: [], disposition: "trash",
    })
  })

  it("deletes a rule only after the confirmation", async () => {
    const api = mockApi(routes({ "DELETE /accounts/acc-1/triage/rules/r2": undefined }))
    const { user } = renderWithRouter(<TriageRulesPage accountId="acc-1" />)
    await user.click((await screen.findAllByRole("button", { name: "Delete the rule for noreply@bank.example" }))[0])
    const dialog = await screen.findByRole("alertdialog")
    expect(api.callsTo("DELETE", "/accounts/acc-1/triage/rules/r2")).toHaveLength(0)
    await user.click(within(dialog).getByRole("button", { name: "Delete" }))
    await waitFor(() => expect(api.callsTo("DELETE", "/accounts/acc-1/triage/rules/r2")).toHaveLength(1))
  })
})
