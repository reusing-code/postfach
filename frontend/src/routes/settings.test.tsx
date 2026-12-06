import { describe, expect, it, onTestFinished, vi } from "vitest"
import { screen, waitFor } from "@testing-library/react"
import { SettingsPage } from "@/routes/settings"
import { getToken, setToken } from "@/lib/api"
import { apiError, mockApi } from "@/test/api-mock"
import { renderWithProviders } from "@/test/render"
import { errorToasts } from "@/test/toasts"

async function fillAndSubmit(user: ReturnType<typeof renderWithProviders>["user"], current: string, next: string) {
  await user.type(screen.getByLabelText("Current Password"), current)
  await user.type(screen.getByLabelText("New Password"), next)
  await user.type(screen.getByLabelText("Confirm Password"), next)
  await user.click(screen.getByRole("button", { name: "Change Password" }))
}

describe("SettingsPage password change", () => {
  it("sends both passwords and stores the new token", async () => {
    setToken("old-jwt")
    const api = mockApi({ "PUT /settings/password": { token: "new-jwt" } })
    const { user } = renderWithProviders(<SettingsPage />)

    await fillAndSubmit(user, "old password", "new password")

    await waitFor(() => expect(getToken()).toBe("new-jwt"))
    expect(api.callsTo("PUT", "/settings/password")[0].body).toEqual({ currentPassword: "old password", newPassword: "new password" })
    expect(await screen.findByText("Password changed.")).toBeInTheDocument()
  })

  it("shows a wrong current password inline and keeps the session", async () => {
    setToken("old-jwt")
    mockApi({ "PUT /settings/password": apiError(403, "current password is incorrect", "wrong_password") })
    const { user } = renderWithProviders(<SettingsPage />)

    await fillAndSubmit(user, "bad password", "new password")

    expect(await screen.findByRole("alert")).toHaveTextContent("The current password is wrong.")
    expect(getToken()).toBe("old-jwt")
  })

  it("checks the confirmation before sending", async () => {
    const api = mockApi({})
    const { user } = renderWithProviders(<SettingsPage />)

    await user.type(screen.getByLabelText("Current Password"), "old password")
    await user.type(screen.getByLabelText("New Password"), "new password")
    await user.type(screen.getByLabelText("Confirm Password"), "other password")
    await user.click(screen.getByRole("button", { name: "Change Password" }))

    expect(screen.getByRole("alert")).toHaveTextContent("Passwords do not match")
    expect(api.calls).toHaveLength(0)
  })
})

// clickedLinks records the links the page clicks instead of following them.
function clickedLinks(): string[] {
  const hrefs: string[] = []
  const click = vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(function (this: HTMLAnchorElement) {
    hrefs.push(`${this.getAttribute("href")} download=${this.hasAttribute("download")}`)
  })
  onTestFinished(() => click.mockRestore())
  return hrefs
}

describe("SettingsPage export", () => {
  it("downloads the archive through a single-use ticket, never with the token in the URL", async () => {
    setToken("session-jwt")
    const api = mockApi({ "POST /export/tickets": { ticket: "t/1+x", expiresAt: "2026-12-06T10:00:00Z" } })
    const links = clickedLinks()
    const { user } = renderWithProviders(<SettingsPage />)

    await user.click(screen.getByRole("button", { name: "Download archive" }))

    await waitFor(() => expect(links).toEqual(["/api/v1/export/download?ticket=t%2F1%2Bx download=true"]))
    expect(api.callsTo("POST", "/export/tickets")[0].body).toEqual({})
    expect(links[0]).not.toContain("session-jwt")
    expect(await screen.findByText("Download started. Your browser saves the file.")).toBeInTheDocument()
  })

  it("shows a running export as an error", async () => {
    mockApi({ "POST /export/tickets": apiError(409, "an export is already running", "export_running") })
    const links = clickedLinks()
    const { user } = renderWithProviders(<SettingsPage />)

    await user.click(screen.getByRole("button", { name: "Download archive" }))

    await waitFor(() => expect(errorToasts()).toEqual(["An export is already running. Wait until its download has finished."]))
    expect(links).toEqual([])
  })
})
