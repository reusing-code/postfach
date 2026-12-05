import { Link } from "@tanstack/react-router"
import { useTranslation } from "react-i18next"
import { LogOut, Menu } from "lucide-react"
import { LanguageSwitcher } from "@/components/language-switcher"
import { Button } from "@/components/ui/button"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"

const navItems = [
  { to: "/", labelKey: "nav.search" },
  { to: "/accounts", labelKey: "nav.accounts" },
  { to: "/settings", labelKey: "nav.settings" },
] as const

const linkClass = "rounded-md px-3 py-2 text-sm font-medium text-muted-foreground hover:bg-accent hover:text-foreground"
const activeClass = "bg-accent text-foreground"

export function AppHeader({ onLogout }: { onLogout: () => void }) {
  const { t } = useTranslation()

  return (
    <header className="border-b">
      <div className="flex h-14 items-center gap-2 px-4">
        <Link to="/" className="mr-2 text-lg font-semibold">
          {t("app.title")}
        </Link>
        <nav aria-label={t("nav.main")} className="hidden flex-1 items-center gap-1 md:flex">
          {navItems.map((item) => (
            <Link
              key={item.to}
              to={item.to}
              className={linkClass}
              activeProps={{ className: activeClass }}
              activeOptions={{ exact: item.to === "/" }}
            >
              {t(item.labelKey)}
            </Link>
          ))}
        </nav>
        <div className="ml-auto flex items-center gap-1">
          <LanguageSwitcher />
          <Button
            variant="ghost"
            size="icon"
            onClick={onLogout}
            aria-label={t("auth.logout")}
            title={t("auth.logout")}
            className="hidden md:inline-flex"
          >
            <LogOut className="h-4 w-4" />
          </Button>
          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <Button variant="ghost" size="icon" aria-label={t("nav.menu")} className="md:hidden">
                <Menu className="h-5 w-5" />
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end">
              {navItems.map((item) => (
                <DropdownMenuItem key={item.to} asChild>
                  <Link to={item.to}>{t(item.labelKey)}</Link>
                </DropdownMenuItem>
              ))}
              <DropdownMenuSeparator />
              <DropdownMenuItem onClick={onLogout}>{t("auth.logout")}</DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>
        </div>
      </div>
    </header>
  )
}
