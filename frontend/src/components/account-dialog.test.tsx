import { useState } from "react"
import { describe, expect, it, vi } from "vitest"
import { fireEvent, screen, waitFor } from "@testing-library/react"
import { AccountDialog } from "@/components/account-dialog"
import { apiError, mockApi } from "@/test/api-mock"
import { renderWithProviders } from "@/test/render"
import type { Account } from "@/types/account"

const account: Account = {
  id: "acc-1",
  kind: "imap",
  name: "Private",
  enabled: true,
  host: "imap.example.com",
  port: 993,
  security: "tls",
  username: "max@example.com",
  hasPassword: true,
  folders: [{ name: "archive", includeSubfolders: true }],
  createdAt: "",
  updatedAt: "",
  lastRun: null,
}

function renderDialog(props: { account?: Account | null; onSubmit?: (input: unknown) => Promise<unknown> } = {}) {
  const onSubmit = vi.fn(props.onSubmit ?? (() => Promise.resolve()))
  const onOpenChange = vi.fn()
  const result = renderWithProviders(
    <AccountDialog open onOpenChange={onOpenChange} account={props.account} onSubmit={onSubmit} />,
  )
  return { ...result, onSubmit, onOpenChange }
}

describe("AccountDialog", () => {
  it("does not send the password when editing without typing one", async () => {
    const { user, onSubmit, onOpenChange } = renderDialog({ account })
    expect(screen.getByLabelText("Password")).toHaveAttribute("placeholder", "unchanged")

    await user.clear(screen.getByLabelText("Name"))
    await user.type(screen.getByLabelText("Name"), "Work")
    await user.click(screen.getByRole("button", { name: "Save" }))

    await waitFor(() => expect(onSubmit).toHaveBeenCalledOnce())
    const input = onSubmit.mock.calls[0][0] as Record<string, unknown>
    expect(input).not.toHaveProperty("password")
    expect(input).toMatchObject({ name: "Work", host: "imap.example.com", port: 993, security: "tls", folders: account.folders })
    await waitFor(() => expect(onOpenChange).toHaveBeenCalledWith(false))
  })

  it("asks for the password again when the connection changes", async () => {
    const { user, onSubmit } = renderDialog({ account })
    await user.clear(screen.getByLabelText("IMAP server"))
    await user.type(screen.getByLabelText("IMAP server"), "evil.example.com")
    await user.click(screen.getByRole("button", { name: "Save" }))
    expect(await screen.findByText("The server, port, security or username changed: enter the password again.")).toBeInTheDocument()
    expect(onSubmit).not.toHaveBeenCalled()

    await user.type(screen.getByLabelText("Password"), "typed")
    await user.click(screen.getByRole("button", { name: "Save" }))
    await waitFor(() => expect(onSubmit).toHaveBeenCalledOnce())
    expect(onSubmit.mock.calls[0][0]).toMatchObject({ host: "evil.example.com", password: "typed" })
  })

  it("translates password_required from a connection test", async () => {
    mockApi({ "POST /accounts/test": apiError(400, "enter the password", "password_required") })
    const { user } = renderDialog({ account })
    await user.clear(screen.getByLabelText("IMAP server"))
    await user.type(screen.getByLabelText("IMAP server"), "other.example.com")
    await user.click(screen.getByRole("button", { name: "Test connection" }))
    expect(await screen.findByRole("alert")).toHaveTextContent("The stored password is only used for the stored server")
  })

  it("sends a typed password", async () => {
    const { user, onSubmit } = renderDialog({ account })
    await user.type(screen.getByLabelText("Password"), "new secret")
    await user.click(screen.getByRole("button", { name: "Save" }))
    await waitFor(() => expect(onSubmit).toHaveBeenCalledOnce())
    expect(onSubmit.mock.calls[0][0]).toMatchObject({ password: "new secret" })
  })

  it("requires a password for a new mailbox", async () => {
    const { user, onSubmit } = renderDialog()
    await user.type(screen.getByLabelText("Name"), "Mail")
    await user.type(screen.getByLabelText("IMAP server"), "imap.example.com")
    await user.type(screen.getByLabelText("Username"), "max")
    await user.click(screen.getByRole("button", { name: "Save" }))
    expect(await screen.findByText("Enter the password.")).toBeInTheDocument()
    expect(onSubmit).not.toHaveBeenCalled()
  })

  it("tests the connection with the stored password and shows the result", async () => {
    const api = mockApi({ "POST /accounts/test": { ok: true } })
    const { user } = renderDialog({ account })

    await user.click(screen.getByRole("button", { name: "Test connection" }))

    expect(await screen.findByText("Connection works.")).toBeInTheDocument()
    expect(api.callsTo("POST", "/accounts/test")[0].body).toEqual({
      accountId: "acc-1",
      host: "imap.example.com",
      port: 993,
      security: "tls",
      username: "max@example.com",
    })
  })

  it("translates a failed connection test", async () => {
    mockApi({ "POST /accounts/test": apiError(422, "the server refused the username or password", "auth_failed") })
    const { user } = renderDialog({ account })
    await user.click(screen.getByRole("button", { name: "Test connection" }))
    expect(await screen.findByRole("alert")).toHaveTextContent("The server refused the username or password.")
  })

  it("loads folders into the picker", async () => {
    mockApi({
      "POST /accounts/folders": {
        folders: [
          { name: "INBOX", delimiter: "/", specialUse: [], selectable: true },
          { name: "archive", delimiter: "/", specialUse: [], selectable: true },
          { name: "archive/2025", delimiter: "/", specialUse: [], selectable: true },
        ],
      },
    })
    const { user } = renderDialog({ account })
    await user.click(screen.getByRole("button", { name: "Load folders" }))
    expect(await screen.findByRole("checkbox", { name: "archive/2025" })).not.toBeChecked()
    expect(screen.getByRole("checkbox", { name: "archive" })).toBeChecked()
  })

  it("warns about an unencrypted connection and shows the Gmail hint", () => {
    renderDialog({ account: { ...account, security: "none" } })
    expect(screen.getByText(/travel in plain text/)).toBeInTheDocument()
    expect(screen.getByText(/imap.gmail.com/)).toBeInTheDocument()
  })

  it("edits only name and enabled of an import account", async () => {
    const { user, onSubmit } = renderDialog({
      account: { ...account, kind: "import", host: "", port: 0, security: "", username: "", hasPassword: false, folders: [] },
    })
    expect(screen.queryByLabelText("IMAP server")).not.toBeInTheDocument()
    expect(screen.queryByRole("button", { name: "Test connection" })).not.toBeInTheDocument()
    await user.click(screen.getByRole("button", { name: "Save" }))
    await waitFor(() => expect(onSubmit).toHaveBeenCalledOnce())
    expect(onSubmit.mock.calls[0][0]).toEqual({ name: "Private", enabled: true })
  })

  it("switches to the import form when the same dialog is reused", async () => {
    const onSubmit = vi.fn(() => Promise.resolve())
    const imported: Account = { ...account, id: "acc-2", kind: "import", host: "", port: 0, security: "", username: "", folders: [] }
    function Harness() {
      const [current, setCurrent] = useState<Account>(account)
      return (
        <>
          <button type="button" onClick={() => setCurrent(imported)}>switch</button>
          <AccountDialog open onOpenChange={() => {}} account={current} onSubmit={onSubmit} />
        </>
      )
    }
    const { user } = renderWithProviders(<Harness />)
    expect(screen.getByLabelText("IMAP server")).toBeInTheDocument()
    fireEvent.click(screen.getByText("switch"))
    expect(screen.queryByLabelText("IMAP server")).not.toBeInTheDocument()
    await user.click(screen.getByRole("button", { name: "Save" }))
    await waitFor(() => expect(onSubmit).toHaveBeenCalledOnce())
    expect(onSubmit.mock.calls[0]).toEqual([{ name: "Private", enabled: true }])
  })
})
