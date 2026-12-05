import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"
import { useState } from "react"
import { screen, waitFor } from "@testing-library/react"
import { MessagePage } from "@/routes/message"
import { setToken } from "@/lib/api"
import { mockApi } from "@/test/api-mock"
import { renderWithRouter } from "@/test/render"
import type { MessageDetail } from "@/types/message"

const base: MessageDetail = {
  id: 7,
  messageId: "m@x",
  date: "2025-11-03T10:00:00Z",
  from: { name: "Max Müller", address: "max@example.com" },
  to: [{ name: "", address: "erika@example.org" }],
  cc: [],
  replyTo: [],
  subject: "Rechnung",
  size: 1234,
  broken: false,
  locations: [{ accountId: "a1", accountName: "Private", kind: "imap", folder: "archive/2025", uid: 3, uidValidity: 1, firstSeenAt: "" }],
  attachments: [],
  text: "",
  textTruncated: false,
  html: "",
  remoteContentBlocked: 0,
}

describe("MessagePage", () => {
  beforeEach(() => setToken("jwt-token"))
  afterEach(() => vi.restoreAllMocks())

  it("shows headers and a back link that keeps the search", async () => {
    mockApi({ "GET /messages/7": { ...base, text: "hi" } })
    renderWithRouter(<MessagePage messageId={7} search={{ q: "rechnung", page: 2 }} />)
    expect(await screen.findByRole("heading", { name: "Rechnung" })).toBeInTheDocument()
    expect(screen.getByText("Max Müller <max@example.com>")).toBeInTheDocument()
    expect(screen.getByText("erika@example.org")).toBeInTheDocument()
    expect(screen.getByText("Private · archive/2025")).toBeInTheDocument()
    expect(screen.getByRole("link", { name: "Back to the search" })).toHaveAttribute("href", "/?q=rechnung&page=2")
  })

  it("blocks remote content until the user asks for it", async () => {
    const api = mockApi({
      "GET /messages/7": { ...base, html: "<p>news</p>", remoteContentBlocked: 2 },
      "GET /messages/7?remote=1": { ...base, html: '<p>news</p><img src="https://x.example/a.png">', remoteContentBlocked: 0 },
    })
    const { user } = renderWithRouter(<MessagePage messageId={7} search={{}} />)

    expect(await screen.findByText("2 remote images were blocked to protect your privacy.")).toBeInTheDocument()
    expect(screen.getByTitle("Message content").getAttribute("srcdoc")).toContain("img-src data:;")
    await user.click(screen.getByRole("button", { name: "Show remote content" }))

    await waitFor(() => expect(api.callsTo("GET", "/messages/7?remote=1")).toHaveLength(1))
    await waitFor(() => expect(screen.getByTitle("Message content").getAttribute("srcdoc")).toContain("img-src data: https:;"))
    expect(screen.queryByRole("button", { name: "Show remote content" })).not.toBeInTheDocument()
  })

  it("asks again for remote content when the message changes", async () => {
    const api = mockApi({
      "GET /messages/7": { ...base, html: "<p>a</p>", remoteContentBlocked: 1 },
      "GET /messages/7?remote=1": { ...base, html: "<p>a</p>", remoteContentBlocked: 0 },
      "GET /messages/8": { ...base, id: 8, html: "<p>b</p>", remoteContentBlocked: 1 },
    })
    function Switcher() {
      const [id, setId] = useState(7)
      return (
        <>
          <button onClick={() => setId(8)}>next</button>
          <MessagePage messageId={id} search={{}} />
        </>
      )
    }
    const { user } = renderWithRouter(<Switcher />)
    await user.click(await screen.findByRole("button", { name: "Show remote content" }))
    await waitFor(() => expect(api.callsTo("GET", "/messages/7?remote=1")).toHaveLength(1))

    await user.click(screen.getByRole("button", { name: "next" }))
    expect(await screen.findByRole("button", { name: "Show remote content" })).toBeInTheDocument()
    expect(api.callsTo("GET", "/messages/8?remote=1")).toHaveLength(0)
    expect(api.callsTo("GET", "/messages/8")).toHaveLength(1)
  })

  it("shows plain text with safe links", async () => {
    mockApi({ "GET /messages/7": { ...base, text: "Pay at https://bank.example/pay. Or javascript:alert(1)" } })
    renderWithRouter(<MessagePage messageId={7} search={{}} />)
    const link = await screen.findByRole("link", { name: "https://bank.example/pay" })
    expect(link).toHaveAttribute("rel", "noopener noreferrer")
    expect(link).toHaveAttribute("target", "_blank")
    expect(screen.queryByRole("link", { name: /javascript/ })).not.toBeInTheDocument()
    expect(screen.queryByTitle("Message content")).not.toBeInTheDocument()
  })

  it("downloads attachments and the .eml with the token in a header", async () => {
    const created = vi.fn(() => "blob:1")
    vi.stubGlobal("URL", Object.assign(URL, { createObjectURL: created, revokeObjectURL: vi.fn() }))
    const click = vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(() => {})
    const api = mockApi({
      "GET /messages/7": { ...base, text: "see attachment", attachments: [{ partId: "2", fileName: "rechnung.pdf", contentType: "application/pdf", size: 2048, inline: false }] },
      "GET /messages/7/attachments/2": () =>
        new Response("PDF", { headers: { "Content-Disposition": "attachment; filename=rechnung.pdf" } }),
      "GET /messages/7/raw": () => new Response("raw", { headers: { "Content-Disposition": "attachment; filename=message-7.eml" } }),
    })
    const { user } = renderWithRouter(<MessagePage messageId={7} search={{}} />)

    await user.click(await screen.findByRole("button", { name: "Download rechnung.pdf" }))
    await waitFor(() => expect(click).toHaveBeenCalledTimes(1))
    await user.click(screen.getByRole("button", { name: "Download .eml" }))
    await waitFor(() => expect(click).toHaveBeenCalledTimes(2))

    for (const path of ["/messages/7/attachments/2", "/messages/7/raw"]) {
      const [call] = api.callsTo("GET", path)
      expect(call.headers.Authorization).toBe("Bearer jwt-token")
      expect(call.path).not.toContain("token")
    }
  })

  it("shows a no-content state", async () => {
    mockApi({ "GET /messages/7": { ...base } })
    renderWithRouter(<MessagePage messageId={7} search={{}} />)
    expect(await screen.findByText(/no text to show/)).toBeInTheDocument()
    expect(screen.getByRole("button", { name: "Download .eml" })).toBeInTheDocument()
  })

  it("does not render HTML in headers", async () => {
    mockApi({ "GET /messages/7": { ...base, subject: "<img src=x onerror=alert(1)>", text: "x" } })
    const { container } = renderWithRouter(<MessagePage messageId={7} search={{}} />)
    expect(await screen.findByRole("heading", { name: "<img src=x onerror=alert(1)>" })).toBeInTheDocument()
    expect(container.querySelector("img")).toBeNull()
  })
})
