import { useState } from "react"
import { describe, expect, it } from "vitest"
import { screen, waitFor, within } from "@testing-library/react"
import { SearchPage } from "@/routes/index"
import type { SearchState } from "@/lib/search-params"
import { mockApi } from "@/test/api-mock"
import { renderWithRouter } from "@/test/render"

const account = {
  id: "acc-1", kind: "imap", name: "Private", enabled: true, host: "h", port: 993, security: "tls", username: "u",
  hasPassword: true, folders: [], createdAt: "", updatedAt: "", lastRun: null,
}

function hit(id: number, subject: string) {
  return {
    id, date: "2025-11-03T10:00:00Z", from: { name: "Max Müller", address: "max@example.com" }, to: [], subject,
    snippet: "snippet text", hasAttachments: id === 1, size: 100, locations: [{ accountId: "acc-1", accountName: "Private", folder: "archive" }],
  }
}

function Harness({ initial = {} }: { initial?: SearchState }) {
  const [state, setState] = useState<SearchState>(initial)
  return (
    <>
      <SearchPage search={state} onSearchChange={setState} />
      <output data-testid="state">{JSON.stringify(state)}</output>
    </>
  )
}

const searchCalls = (api: ReturnType<typeof mockApi>) => api.calls.filter((c) => c.path.startsWith("/messages?")).map((c) => c.path)

describe("SearchPage", () => {
  it("lists the newest messages and searches as you type", async () => {
    const api = mockApi({
      "GET /accounts": { items: [account] },
      "GET /archive/folders": { items: [] },
      "GET /messages": (call: { path: string }) =>
        call.path.includes("q=rechnung") ? { items: [hit(1, "Rechnung")], total: 1, page: 1, pageSize: 50 } : { items: [hit(1, "Rechnung"), hit(2, "Urlaub")], total: 2, page: 1, pageSize: 50 },
    })
    const { user } = renderWithRouter(<Harness />)

    expect(await screen.findByText("Urlaub")).toBeInTheDocument()
    expect(screen.getByText("2 messages")).toBeInTheDocument()
    expect(searchCalls(api)[0]).toBe("/messages?page=1&pageSize=50")

    await user.type(screen.getByRole("searchbox", { name: "Search the archive" }), "rechnung")
    await waitFor(() => expect(screen.queryByText("Urlaub")).not.toBeInTheDocument())
    expect(searchCalls(api).at(-1)).toBe("/messages?q=rechnung&page=1&pageSize=50")
    expect(searchCalls(api).filter((p) => p.includes("q=r"))).toHaveLength(1)
    const link = screen.getByRole("link", { name: /Rechnung/ })
    expect(link).toHaveAttribute("href", "/messages/1?q=rechnung")
  })

  it("sends the filters as query parameters", async () => {
    const api = mockApi({
      "GET /accounts": { items: [account] },
      "GET /archive/folders": { items: [{ accountId: "acc-1", accountName: "Private", folder: "archive", messages: 3 }] },
      "GET /messages": { items: [], total: 0, page: 1, pageSize: 50 },
    })
    const { user } = renderWithRouter(<Harness />)
    await screen.findByText("No messages match.")

    await user.selectOptions(screen.getByLabelText("Mailbox"), "acc-1")
    await user.selectOptions(screen.getByLabelText("Folder"), "archive")
    await user.type(screen.getByLabelText("From date"), "2025-01-01")
    await user.click(screen.getByLabelText("With attachments"))

    await waitFor(() =>
      expect(searchCalls(api).at(-1)).toBe("/messages?accountId=acc-1&folder=archive&dateFrom=2025-01-01&hasAttachments=true&page=1&pageSize=50"),
    )
    await user.click(screen.getByRole("button", { name: "Clear filters" }))
    await waitFor(() => expect(searchCalls(api).at(-1)).toBe("/messages?page=1&pageSize=50"))
  })

  it("pages through the results", async () => {
    const api = mockApi({
      "GET /accounts": { items: [account] },
      "GET /archive/folders": { items: [] },
      "GET /messages": { items: [hit(1, "One")], total: 120, page: 1, pageSize: 50 },
    })
    const { user } = renderWithRouter(<Harness initial={{ q: "x" }} />)
    await screen.findByText("One")
    await user.click(screen.getByRole("button", { name: "Next page" }))
    await waitFor(() => expect(searchCalls(api).at(-1)).toBe("/messages?q=x&page=2&pageSize=50"))
    expect(within(screen.getByRole("navigation", { name: "Result pages" })).getByRole("button", { name: "Page 3" })).toBeInTheDocument()
  })

  it("shows the empty state without mailboxes", async () => {
    mockApi({ "GET /accounts": { items: [] }, "GET /archive/folders": { items: [] }, "GET /messages": { items: [], total: 0, page: 1, pageSize: 50 } })
    renderWithRouter(<Harness />)
    const link = await screen.findByRole("link", { name: "Add a mailbox" })
    expect(link).toHaveAttribute("href", "/accounts")
  })

  it("renders subjects and snippets as text", async () => {
    mockApi({
      "GET /accounts": { items: [account] },
      "GET /archive/folders": { items: [] },
      "GET /messages": { items: [{ ...hit(1, "<b>bold</b><img src=x onerror=alert(1)>"), snippet: "<script>x</script>" }], total: 1, page: 1, pageSize: 50 },
    })
    const { container } = renderWithRouter(<Harness />)
    expect(await screen.findByText("<b>bold</b><img src=x onerror=alert(1)>")).toBeInTheDocument()
    expect(screen.getByText("<script>x</script>")).toBeInTheDocument()
    expect(container.querySelector("b, img, script")).toBeNull()
  })
})
