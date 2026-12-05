import { createRoute } from "@tanstack/react-router"
import { useTranslation } from "react-i18next"
import { rootRoute } from "./__root"

export const indexRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/",
  component: HomePage,
})

export function HomePage() {
  const { t } = useTranslation()
  return (
    <div className="space-y-2">
      <h1 className="text-2xl font-bold">{t("app.title")}</h1>
      <p className="text-muted-foreground">{t("app.tagline")}</p>
    </div>
  )
}
