import { describe, expect, it } from "vitest"
import { screen, waitFor } from "@testing-library/react"
import { SettingsPage } from "@/routes/settings"
import { getToken, setToken } from "@/lib/api"
import { apiError, mockApi } from "@/test/api-mock"
import { renderWithProviders } from "@/test/render"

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
