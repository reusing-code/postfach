import { describe, expect, it, vi } from "vitest"
import { screen, waitFor } from "@testing-library/react"
import { LoginPage } from "@/routes/login"
import { AuthProvider } from "@/hooks/use-auth"
import { getToken } from "@/lib/api"
import { apiError, mockApi } from "@/test/api-mock"
import { renderWithProviders } from "@/test/render"

const navigate = vi.fn()

vi.mock("@tanstack/react-router", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-router")>()),
  useNavigate: () => navigate,
}))

function renderLogin() {
  return renderWithProviders(
    <AuthProvider>
      <LoginPage />
    </AuthProvider>,
  )
}

describe("LoginPage", () => {
  it("offers sign up while registration is open", async () => {
    const api = mockApi({
      "GET /auth/config": { registrationOpen: true },
      "POST /auth/register": { token: "jwt-new", user: { id: "u1", email: "max@example.com", createdAt: "" } },
    })
    const { user } = renderLogin()

    await user.click(await screen.findByRole("button", { name: "Don't have an account? Sign up" }))
    expect(screen.getByText("Create an account")).toBeInTheDocument()
    await user.type(screen.getByLabelText("Email"), "max@example.com")
    await user.type(screen.getByLabelText("Password"), "correct horse")
    await user.type(screen.getByLabelText("Confirm Password"), "correct horse")
    await user.click(screen.getByRole("button", { name: "Sign Up" }))

    await waitFor(() => expect(navigate).toHaveBeenCalledWith({ to: "/" }))
    expect(api.callsTo("POST", "/auth/register")[0].body).toEqual({ email: "max@example.com", password: "correct horse" })
    expect(getToken()).toBe("jwt-new")
  })

  it("hides sign up when registration is closed", async () => {
    const api = mockApi({ "GET /auth/config": { registrationOpen: false } })
    renderLogin()

    await waitFor(() => expect(api.callsTo("GET", "/auth/config")).toHaveLength(1))
    expect(screen.getByText("Sign in to your account")).toBeInTheDocument()
    expect(screen.queryByRole("button", { name: "Don't have an account? Sign up" })).not.toBeInTheDocument()
    expect(screen.queryByLabelText("Confirm Password")).not.toBeInTheDocument()
  })

  it("shows a wrong password inline and stays on the page", async () => {
    navigate.mockClear()
    mockApi({
      "GET /auth/config": { registrationOpen: false },
      "POST /auth/login": apiError(401, "invalid credentials", "invalid_credentials"),
    })
    const { user } = renderLogin()

    await user.type(screen.getByLabelText("Email"), "max@example.com")
    await user.type(screen.getByLabelText("Password"), "wrong password")
    await user.click(screen.getByRole("button", { name: "Sign In" }))

    expect(await screen.findByRole("alert")).toHaveTextContent("Wrong email or password.")
    expect(navigate).not.toHaveBeenCalled()
    expect(getToken()).toBeNull()
  })
})
