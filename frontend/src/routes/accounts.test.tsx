import { describe, expect, it } from "vitest"
import { screen, waitFor, within } from "@testing-library/react"
import { AccountsPage } from "@/routes/accounts"
import { mockApi } from "@/test/api-mock"
import { renderWithProviders } from "@/test/render"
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
    renderWithProviders(<AccountsPage />)
    expect(await screen.findByText("No mailbox yet. Add one to start backing up.")).toBeInTheDocument()
  })

  it("lists accounts with an import badge", async () => {
    mockApi({ "GET /accounts": { items: [imapAccount, importAccount] } })
    renderWithProviders(<AccountsPage />)
    expect((await screen.findAllByText("Private")).length).toBeGreaterThan(0)
    expect(screen.getAllByText("Import").length).toBeGreaterThan(0)
    expect(screen.getAllByText("2 folders").length).toBeGreaterThan(0)
  })

  it("asks before deleting", async () => {
    const api = mockApi({ "GET /accounts": { items: [imapAccount] }, "DELETE /accounts/acc-1": undefined })
    const { user } = renderWithProviders(<AccountsPage />)

    await user.click((await screen.findAllByRole("button", { name: "Delete Private" }))[0])
    const dialog = await screen.findByRole("alertdialog")
    expect(api.callsTo("DELETE", "/accounts/acc-1")).toHaveLength(0)

    await user.click(within(dialog).getByRole("button", { name: "Delete" }))
    await waitFor(() => expect(api.callsTo("DELETE", "/accounts/acc-1")).toHaveLength(1))
  })

  it("disables an account without sending a password", async () => {
    const api = mockApi({ "GET /accounts": { items: [imapAccount] }, "PUT /accounts/acc-1": { ...imapAccount, enabled: false } })
    const { user } = renderWithProviders(<AccountsPage />)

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
    const { user } = renderWithProviders(<AccountsPage />)
    await user.click((await screen.findAllByRole("switch", { name: "Back up Mailstore" }))[0])
    await waitFor(() => expect(api.callsTo("PUT", "/accounts/acc-2")).toHaveLength(1))
    expect(api.callsTo("PUT", "/accounts/acc-2")[0].body).toEqual({ name: "Mailstore", enabled: false })
  })
})
