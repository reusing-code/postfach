import { describe, expect, it, vi } from "vitest"
import { screen } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { RouterProvider, createMemoryHistory, createRootRoute, createRouter } from "@tanstack/react-router"
import { render } from "@testing-library/react"
import { AppHeader } from "@/components/app-header"

function renderHeader(onLogout = vi.fn()) {
  const rootRoute = createRootRoute({ component: () => <AppHeader onLogout={onLogout} /> })
  const router = createRouter({ routeTree: rootRoute, history: createMemoryHistory({ initialEntries: ["/"] }) })
  render(<RouterProvider router={router} />)
  return onLogout
}

describe("AppHeader", () => {
  it("has the navigation links and a labelled menu button", async () => {
    renderHeader()
    const nav = await screen.findByRole("navigation", { name: "Main navigation" })
    expect(nav).toHaveTextContent("Search")
    expect(nav).toHaveTextContent("Settings")
    expect(screen.getByRole("button", { name: "Menu" })).toBeInTheDocument()
  })

  it("logs out from the mobile menu", async () => {
    const onLogout = renderHeader()
    const user = userEvent.setup()
    await user.click(await screen.findByRole("button", { name: "Menu" }))
    await user.click(await screen.findByRole("menuitem", { name: "Logout" }))
    expect(onLogout).toHaveBeenCalledOnce()
  })
})
