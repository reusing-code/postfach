import { createElement, lazy } from "react"
import { createRoute, createRouter } from "@tanstack/react-router"
import { parseSearch } from "@/lib/search-params"
import { rootRoute } from "./__root"
import { indexRoute } from "./index"
import { loginRoute } from "./login"

const SettingsPage = lazy(() => import("./settings").then((module) => ({ default: module.SettingsPage })))

export const settingsRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/settings",
  component: SettingsPage,
})

const AccountsPage = lazy(() => import("./accounts").then((module) => ({ default: module.AccountsPage })))

export const accountsRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/accounts",
  component: AccountsPage,
})

const AccountRunsPage = lazy(() => import("./account-runs").then((module) => ({ default: module.AccountRunsPage })))

export const accountRunsRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/accounts/$accountId/runs",
  component: function AccountRunsRoute() {
    const { accountId } = accountRunsRoute.useParams()
    return createElement(AccountRunsPage, { accountId })
  },
})

const TriagePage = lazy(() => import("./triage").then((module) => ({ default: module.TriagePage })))

export const triageRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/accounts/$accountId/triage",
  component: function TriageRoute() {
    const { accountId } = triageRoute.useParams()
    return createElement(TriagePage, { accountId })
  },
})

const TriageRulesPage = lazy(() => import("./triage-rules").then((module) => ({ default: module.TriageRulesPage })))

export const triageRulesRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/accounts/$accountId/triage/rules",
  component: function TriageRulesRoute() {
    const { accountId } = triageRulesRoute.useParams()
    return createElement(TriageRulesPage, { accountId })
  },
})

const MessagePage = lazy(() => import("./message").then((module) => ({ default: module.MessagePage })))

export const messageRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/messages/$messageId",
  validateSearch: parseSearch,
  component: function MessageRoute() {
    const { messageId } = messageRoute.useParams()
    const search = messageRoute.useSearch()
    return createElement(MessagePage, { messageId: Number(messageId), search })
  },
})

const routeTree = rootRoute.addChildren([indexRoute, loginRoute, accountsRoute, accountRunsRoute, triageRoute, triageRulesRoute, messageRoute, settingsRoute])

export const router = createRouter({ routeTree })

declare module "@tanstack/react-router" {
  interface Register {
    router: typeof router
  }
}
