import { describe, expect, it, onTestFinished, vi } from "vitest"
import { screen, waitFor, within } from "@testing-library/react"
import { AccountsPage } from "@/routes/accounts"
import { apiError, mockApi } from "@/test/api-mock"
import { errorToasts } from "@/test/toasts"
import { renderWithRouter } from "@/test/render"
import type { Account } from "@/types/account"

const imapAccount: Account = {
  id: "acc-1",
  kind: "imap",
  name: "Private",
  enabled: true,
  host: "imap.example.com",
  port: 993,
  security: "tls",
  username: "max@example.com",
  hasPassword: true,
  folders: [{ name: "archive", includeSubfolders: true }, { name: "sent", includeSubfolders: false }],
  createdAt: "",
  updatedAt: "",
  lastRun: null,
}

const importAccount: Account = {
  ...imapAccount,
  id: "acc-2",
  kind: "import",
  name: "Mailstore",
  host: "",
  port: 0,
  security: "",
  username: "",
  hasPassword: false,
  folders: [],
}

describe("AccountsPage", () => {
  it("shows an empty state", async () => {
    mockApi({ "GET /accounts": { items: [] } })
    renderWithRouter(<AccountsPage />)
    expect(await screen.findByText("No mailbox yet. Add one to start backing up.")).toBeInTheDocument()
  })

  it("lists accounts with an import badge", async () => {
    mockApi({ "GET /accounts": { items: [imapAccount, importAccount] } })
    renderWithRouter(<AccountsPage />)
    expect((await screen.findAllByText("Private")).length).toBeGreaterThan(0)
    expect(screen.getAllByText("Import").length).toBeGreaterThan(0)
    expect(screen.getAllByText("2 folders").length).toBeGreaterThan(0)
  })

  it("shows a hint for an enabled mailbox without folders", async () => {
    const hint = "No folders selected – not backed up automatically"
    const empty: Account = { ...imapAccount, folders: [] }
    mockApi({ "GET /accounts": { items: [empty] } })
    const first = renderWithRouter(<AccountsPage />)
    expect((await screen.findAllByText(hint)).length).toBeGreaterThan(0)
    first.unmount()

    mockApi({ "GET /accounts": { items: [imapAccount, importAccount, { ...empty, id: "acc-3", name: "Off", enabled: false }] } })
    renderWithRouter(<AccountsPage />)
    expect((await screen.findAllByText("Private")).length).toBeGreaterThan(0)
    expect(screen.queryByText(hint)).toBeNull()
  })

  it("asks before deleting", async () => {
    const api = mockApi({ "GET /accounts": { items: [imapAccount] }, "DELETE /accounts/acc-1": undefined })
    const { user } = renderWithRouter(<AccountsPage />)

    await user.click((await screen.findAllByRole("button", { name: "Delete Private" }))[0])
    const dialog = await screen.findByRole("alertdialog")
    expect(api.callsTo("DELETE", "/accounts/acc-1")).toHaveLength(0)

    await user.click(within(dialog).getByRole("button", { name: "Delete" }))
    await waitFor(() => expect(api.callsTo("DELETE", "/accounts/acc-1")).toHaveLength(1))
  })

  it("disables an account without sending a password", async () => {
    const api = mockApi({ "GET /accounts": { items: [imapAccount] }, "PUT /accounts/acc-1": { ...imapAccount, enabled: false } })
    const { user } = renderWithRouter(<AccountsPage />)

    await user.click((await screen.findAllByRole("switch", { name: "Back up Private" }))[0])

    await waitFor(() => expect(api.callsTo("PUT", "/accounts/acc-1")).toHaveLength(1))
    const body = api.callsTo("PUT", "/accounts/acc-1")[0].body as Record<string, unknown>
    expect(body).toEqual({
      name: "Private",
      enabled: false,
      host: "imap.example.com",
      port: 993,
      security: "tls",
      username: "max@example.com",
      folders: imapAccount.folders,
    })
  })

  it("toggles an import account with name and enabled only", async () => {
    const api = mockApi({ "GET /accounts": { items: [importAccount] }, "PUT /accounts/acc-2": { ...importAccount, enabled: false } })
    const { user } = renderWithRouter(<AccountsPage />)
    await user.click((await screen.findAllByRole("switch", { name: "Back up Mailstore" }))[0])
    await waitFor(() => expect(api.callsTo("PUT", "/accounts/acc-2")).toHaveLength(1))
    expect(api.callsTo("PUT", "/accounts/acc-2")[0].body).toEqual({ name: "Mailstore", enabled: false })
  })

  it("backs up an account and disables the button for disabled, busy and import accounts", async () => {
    const disabled = { ...imapAccount, id: "acc-3", name: "Off", enabled: false }
    const busy = { ...imapAccount, id: "acc-4", name: "Busy", backup: { state: "queued" as const } }
    const api = mockApi({
      "GET /accounts": { items: [imapAccount, disabled, busy, importAccount] },
      "POST /accounts/acc-1/backup": { runId: "run-1" },
    })
    const { user } = renderWithRouter(<AccountsPage />)

    const start = (await screen.findAllByRole("button", { name: "Back up Private now" }))[0]
    expect(start).toBeEnabled()
    expect(screen.getAllByRole("button", { name: "Back up Off now" })[0]).toBeDisabled()
    expect(screen.getAllByRole("button", { name: "Back up Busy now" })[0]).toBeDisabled()
    expect(screen.queryByRole("button", { name: "Back up Mailstore now" })).not.toBeInTheDocument()
    expect(screen.getAllByText("Queued").length).toBeGreaterThan(0)

    await user.click(start)
    await waitFor(() => expect(api.callsTo("POST", "/accounts/acc-1/backup")).toHaveLength(1))
  })

  it("lists mailboxes with a possible backup first", async () => {
    const disabled = { ...imapAccount, id: "acc-3", name: "Off", enabled: false }
    const work = { ...imapAccount, id: "acc-5", name: "Work" }
    mockApi({ "GET /accounts": { items: [disabled, importAccount, imapAccount, work] } })
    renderWithRouter(<AccountsPage />)

    await screen.findAllByText("Private")
    const names = within(screen.getByRole("table"))
      .getAllByRole("row")
      .slice(1)
      .map((row) => within(row).getAllByRole("cell")[0].textContent)
    expect(names.map((n) => n?.replace(/Import|Disabled/g, ""))).toEqual(["Private", "Work", "Off", "Mailstore"])
  })

  it("downloads one mailbox, imports included, as an archive", async () => {
    const api = mockApi({
      "GET /accounts": { items: [imapAccount, importAccount] },
      "POST /export/tickets": { ticket: "tk", expiresAt: "" },
    })
    const hrefs: string[] = []
    const click = vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(function (this: HTMLAnchorElement) {
      hrefs.push(this.getAttribute("href") ?? "")
    })
    onTestFinished(() => click.mockRestore())
    const { user } = renderWithRouter(<AccountsPage />)

    await user.click((await screen.findAllByRole("button", { name: "Download Mailstore as archive" }))[0])

    await waitFor(() => expect(hrefs).toEqual(["/api/v1/export/download?ticket=tk"]))
    expect(api.callsTo("POST", "/export/tickets")[0].body).toEqual({ accountId: "acc-2" })
  })

  it("translates a refused start", async () => {
    mockApi({
      "GET /accounts": { items: [imapAccount] },
      "POST /accounts/acc-1/backup": apiError(409, "a backup of this mailbox is running", "backup_running"),
    })
    const { user } = renderWithRouter(<AccountsPage />)
    await user.click((await screen.findAllByRole("button", { name: "Back up Private now" }))[0])
    await waitFor(() => expect(errorToasts()).toEqual(["A backup of this mailbox is running."]))
  })

  it("backs up all and shows progress of a running backup", async () => {
    const running = { ...imapAccount, backup: { state: "running" as const, runId: "run-9" } }
    const api = mockApi({
      "GET /accounts": { items: [running, { ...imapAccount, id: "acc-5", name: "Work" }] },
      "GET /runs/run-9": {
        id: "run-9", accountId: "acc-1", trigger: "manual", state: "running", errorCode: "", currentFolder: "archive/2025",
        startedAt: "2026-01-01T10:00:00Z", finishedAt: null, seen: 40, fetched: 12, stored: 11, duplicates: 1, skipped: 0, failed: 0, bytes: 4096,
      },
      "POST /backup": { queued: ["acc-5"] },
    })
    const { user } = renderWithRouter(<AccountsPage />)

    expect((await screen.findAllByText("Backing up archive/2025")).length).toBeGreaterThan(0)
    await user.click(screen.getByRole("button", { name: "Back up all" }))
    await waitFor(() => expect(api.callsTo("POST", "/backup")).toHaveLength(1))
  })

  it("shows the last run and links to the history", async () => {
    const lastRun = {
      id: "run-1", accountId: "acc-1", trigger: "manual" as const, state: "failed" as const, errorCode: "auth_failed", currentFolder: "",
      startedAt: "2026-01-01T10:00:00Z", finishedAt: "2026-01-01T10:01:00Z", seen: 0, fetched: 0, stored: 0, duplicates: 0, skipped: 0, failed: 0, bytes: 0,
    }
    mockApi({ "GET /accounts": { items: [{ ...imapAccount, backup: { state: "idle" }, lastRun }] } })
    renderWithRouter(<AccountsPage />)
    expect((await screen.findAllByText("Failed")).length).toBeGreaterThan(0)
    expect(screen.getAllByText("The server refused the username or password.").length).toBeGreaterThan(0)
    const link = screen.getAllByRole("link", { name: "History of Private" })[0]
    expect(link).toHaveAttribute("href", "/accounts/acc-1/runs")
  })

  describe("triage entry", () => {
    const withTriage: Account = { ...imapAccount, triage: { paperlessFolder: "", kontorFolders: [], archivePattern: "archive/{year}", trashFolder: "" } }

    it("is hidden while the LLM capability is off", async () => {
      mockApi({ "GET /accounts": { items: [withTriage] }, "GET /capabilities": { llm: false } })
      renderWithRouter(<AccountsPage />)
      expect((await screen.findAllByText("Private")).length).toBeGreaterThan(0)
      expect(screen.queryByRole("link", { name: "Triage the inbox of Private" })).toBeNull()
    })

    it("is shown for an enabled IMAP mailbox in both layouts when the capability is on", async () => {
      mockApi({ "GET /accounts": { items: [withTriage] }, "GET /capabilities": { llm: true } })
      renderWithRouter(<AccountsPage />)
      const links = await screen.findAllByRole("link", { name: "Triage the inbox of Private" })
      expect(links).toHaveLength(2)
      expect(links[0]).toHaveAttribute("href", "/accounts/acc-1/triage")
      const rules = screen.getAllByRole("link", { name: "Triage rules of Private" })
      expect(rules).toHaveLength(2)
      expect(rules[0]).toHaveAttribute("href", "/accounts/acc-1/triage/rules")
    })

    it("is hidden for import and disabled mailboxes", async () => {
      mockApi({
        "GET /accounts": { items: [{ ...importAccount, triage: undefined }, { ...withTriage, id: "acc-3", name: "Off", enabled: false }] },
        "GET /capabilities": { llm: true },
      })
      renderWithRouter(<AccountsPage />)
      expect((await screen.findAllByText("Mailstore")).length).toBeGreaterThan(0)
      await waitFor(() => expect(screen.queryAllByRole("link", { name: /Triage the inbox/ })).toHaveLength(0))
      // A disabled mailbox keeps its rules editable.
      expect(screen.queryAllByRole("link", { name: "Triage rules of Mailstore" })).toHaveLength(0)
      expect(screen.getAllByRole("link", { name: "Triage rules of Off" })).toHaveLength(2)
    })
  })
})
