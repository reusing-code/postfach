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

const triageAccount: Account = {
  ...account,
  triage: {
    paperlessFolder: "Paperless",
    kontorFolders: [{ id: "0a1b2c3d", label: "Kontor", folder: "Kontor/Inbox" }],
    archivePattern: "archive/{year}",
    trashFolder: "",
  },
}

describe("AccountDialog triage settings", () => {
  it("hides them while the LLM capability is off", async () => {
    mockApi({ "GET /capabilities": { llm: false } })
    renderDialog({ account: triageAccount })
    await screen.findByLabelText("Name")
    expect(screen.queryByText("Inbox triage")).toBeNull()
  })

  it("hides them when the capability cannot be read", async () => {
    mockApi({})
    renderDialog({ account: triageAccount })
    await screen.findByLabelText("Name")
    expect(screen.queryByText("Inbox triage")).toBeNull()
  })

  it("hides them for import accounts", async () => {
    mockApi({ "GET /capabilities": { llm: true } })
    renderDialog({ account: { ...triageAccount, kind: "import", triage: undefined } })
    await screen.findByLabelText("Name")
    expect(screen.queryByText("Inbox triage")).toBeNull()
  })

  it("shows them and sends them with the preserved target IDs", async () => {
    mockApi({ "GET /capabilities": { llm: true } })
    const { user, onSubmit } = renderDialog({ account: triageAccount })
    expect(await screen.findByText("Inbox triage")).toBeInTheDocument()
    expect(screen.getByLabelText("Paperless folder")).toHaveValue("Paperless")
    expect(screen.getByLabelText("Label of Kontor folder 1")).toHaveValue("Kontor")
    expect(screen.getByLabelText("Archive folder")).toHaveValue("archive/{year}")

    await user.clear(screen.getByLabelText("Label of Kontor folder 1"))
    await user.type(screen.getByLabelText("Label of Kontor folder 1"), "Kontor 2")
    await user.type(screen.getByLabelText("Trash folder"), "Bin")
    await user.click(screen.getByRole("button", { name: "Save" }))

    await waitFor(() => expect(onSubmit).toHaveBeenCalledOnce())
    expect(onSubmit.mock.calls[0][0]).toMatchObject({
      triage: {
        paperlessFolder: "Paperless",
        kontorFolders: [{ id: "0a1b2c3d", label: "Kontor 2", folder: "Kontor/Inbox" }],
        archivePattern: "archive/{year}",
        trashFolder: "Bin",
      },
    })
  })

  it("omits them when the connection changed", async () => {
    mockApi({ "GET /capabilities": { llm: true } })
    const { user, onSubmit } = renderDialog({ account: triageAccount })
    await screen.findByText("Inbox triage")
    await user.clear(screen.getByLabelText("IMAP server"))
    await user.type(screen.getByLabelText("IMAP server"), "other.example.com")
    await user.type(screen.getByLabelText("Password"), "typed")
    await user.click(screen.getByRole("button", { name: "Save" }))
    await waitFor(() => expect(onSubmit).toHaveBeenCalledOnce())
    expect(onSubmit.mock.calls[0][0]).toMatchObject({ host: "other.example.com" })
    expect(onSubmit.mock.calls[0][0]).not.toHaveProperty("triage")
  })

  it("does not send them while the capability is off", async () => {
    mockApi({ "GET /capabilities": { llm: false } })
    const { user, onSubmit } = renderDialog({ account: triageAccount })
    await screen.findByLabelText("Name")
    await user.click(screen.getByRole("button", { name: "Save" }))
    await waitFor(() => expect(onSubmit).toHaveBeenCalledOnce())
    expect(onSubmit.mock.calls[0][0]).not.toHaveProperty("triage")
  })

  it("adds and removes Kontor folders, drops empty rows and asks for a missing label", async () => {
    mockApi({ "GET /capabilities": { llm: true } })
    const { user, onSubmit } = renderDialog({ account })
    await screen.findByText("Inbox triage")
    expect(screen.getByLabelText("Archive folder")).toHaveValue("archive/{year}")

    await user.click(screen.getByRole("button", { name: "Add Kontor folder" }))
    await user.click(screen.getByRole("button", { name: "Add Kontor folder" }))
    expect(screen.getByLabelText("Label of Kontor folder 2")).toBeInTheDocument()
    await user.type(screen.getByLabelText("Folder of Kontor folder 1"), "Kontor")
    await user.click(screen.getByRole("button", { name: "Save" }))
    expect(await screen.findByText("Enter a label for this folder.")).toBeInTheDocument()
    expect(onSubmit).not.toHaveBeenCalled()

    await user.type(screen.getByLabelText("Label of Kontor folder 1"), "Kontor")
    await user.click(screen.getByRole("button", { name: "Remove Kontor folder 2" }))
    expect(screen.queryByLabelText("Label of Kontor folder 2")).toBeNull()
    await user.click(screen.getByRole("button", { name: "Add Kontor folder" }))
    await user.click(screen.getByRole("button", { name: "Save" }))
    await waitFor(() => expect(onSubmit).toHaveBeenCalledOnce())
    expect(onSubmit.mock.calls[0][0]).toMatchObject({ triage: { kontorFolders: [{ label: "Kontor", folder: "Kontor" }] } })
    const sent = onSubmit.mock.calls[0][0] as { triage: { kontorFolders: { id?: string }[] } }
    expect(sent.triage.kontorFolders[0]).not.toHaveProperty("id")
  })

  it("limits Kontor folders to ten and validates the archive pattern", async () => {
    mockApi({ "GET /capabilities": { llm: true } })
    const { user, onSubmit } = renderDialog({ account })
    await screen.findByText("Inbox triage")
    for (let i = 0; i < 10; i++) await user.click(screen.getByRole("button", { name: "Add Kontor folder" }))
    expect(screen.getByRole("button", { name: "Add Kontor folder" })).toBeDisabled()
    for (let i = 10; i >= 1; i--) await user.click(screen.getByRole("button", { name: `Remove Kontor folder ${i}` }))

    fireEvent.change(screen.getByLabelText("Archive folder"), { target: { value: "archive/{month}" } })
    await user.click(screen.getByRole("button", { name: "Save" }))
    expect(await screen.findByText("Use only {year} in braces.")).toBeInTheDocument()
    expect(onSubmit).not.toHaveBeenCalled()
  })

  it("suggests the loaded folders and shows the detected Trash folder", async () => {
    mockApi({
      "GET /capabilities": { llm: true },
      "POST /accounts/folders": {
        folders: [
          { name: "INBOX", delimiter: "/", specialUse: [], selectable: true },
          { name: "Papierkorb", delimiter: "/", specialUse: ["trash"], selectable: true },
          { name: "Parent", delimiter: "/", specialUse: [], selectable: false },
        ],
      },
    })
    const { user, container } = renderDialog({ account })
    await screen.findByText("Inbox triage")
    expect(screen.getByLabelText("Trash folder")).toHaveAttribute("placeholder", "detected automatically")
    await user.click(screen.getByRole("button", { name: "Load folders" }))
    await waitFor(() => expect(screen.getByLabelText("Trash folder")).toHaveAttribute("placeholder", "Papierkorb"))
    const options = [...container.ownerDocument.querySelectorAll("datalist option")].map((o) => o.getAttribute("value"))
    expect(options).toContain("Papierkorb")
    expect(options).not.toContain("Parent")
  })
})
