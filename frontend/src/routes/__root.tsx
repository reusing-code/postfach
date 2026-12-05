import { Suspense, useEffect } from "react"
import { createRootRoute, Outlet, useMatchRoute, useNavigate } from "@tanstack/react-router"
import { useTranslation } from "react-i18next"
import { AppHeader } from "@/components/app-header"
import { useAuth } from "@/hooks/use-auth"

export const rootRoute = createRootRoute({
  component: RootLayout,
})

function RootLayout() {
  const { t } = useTranslation()
  const { isAuthenticated, logout } = useAuth()
  const matchRoute = useMatchRoute()
  const navigate = useNavigate()
  const isLoginPage = matchRoute({ to: "/login" })

  useEffect(() => {
    if (!isAuthenticated && !isLoginPage) {
      void navigate({ to: "/login" })
    }
  }, [isAuthenticated, isLoginPage, navigate])

  if (isLoginPage) {
    return <Outlet />
  }
  if (!isAuthenticated) {
    return null
  }

  return (
    <div className="flex min-h-screen flex-col bg-background">
      <AppHeader onLogout={logout} />
      <main className="mx-auto w-full max-w-5xl flex-1 px-4 py-6 md:px-6">
        <Suspense fallback={<div className="text-sm text-muted-foreground">{t("common.loading")}</div>}>
          <Outlet />
        </Suspense>
      </main>
    </div>
  )
}
