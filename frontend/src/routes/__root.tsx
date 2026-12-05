import { createRootRoute, Outlet } from "@tanstack/react-router"

export const rootRoute = createRootRoute({
  component: RootLayout,
})

function RootLayout() {
  return (
    <div className="flex min-h-screen flex-col bg-background">
      <main className="flex-1 px-4 py-6 md:px-6">
        <Outlet />
      </main>
    </div>
  )
}
