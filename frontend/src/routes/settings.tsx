import { useState } from "react"
import { useTranslation } from "react-i18next"
import { toast } from "sonner"
import { Download } from "lucide-react"
import { useExport } from "@/hooks/use-export"
import { usePageTitle } from "@/hooks/use-page-title"
import { useChangePassword } from "@/hooks/use-settings"
import { errorMessage } from "@/lib/error-codes"
import { Button } from "@/components/ui/button"
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"

export function SettingsPage() {
  const { t } = useTranslation()
  usePageTitle(t("nav.settings"), t("app.title"))

  return (
    <div className="space-y-6">
      <h1 className="text-2xl font-bold">{t("nav.settings")}</h1>
      <ExportCard />
      <PasswordSettingsCard />
    </div>
  )
}

function ExportCard() {
  const { t } = useTranslation()
  const startExport = useExport()
  return (
    <Card>
      <CardHeader>
        <CardTitle>{t("export.title")}</CardTitle>
        <CardDescription>{t("export.description")}</CardDescription>
      </CardHeader>
      <CardContent>
        <Button variant="outline" disabled={startExport.isPending} onClick={() => startExport.mutate(undefined)}>
          <Download className="h-4 w-4" />
          {t("export.download")}
        </Button>
      </CardContent>
    </Card>
  )
}

function PasswordSettingsCard() {
  const { t } = useTranslation()
  const changePassword = useChangePassword()
  const [currentPassword, setCurrentPassword] = useState("")
  const [newPassword, setNewPassword] = useState("")
  const [confirmPassword, setConfirmPassword] = useState("")
  const [error, setError] = useState("")

  function handleSubmit(e: React.FormEvent) {
    e.preventDefault()
    setError("")
    if (newPassword.length < 8) {
      setError(t("auth.passwordTooShort"))
      return
    }
    if (newPassword !== confirmPassword) {
      setError(t("auth.passwordMismatch"))
      return
    }
    changePassword.mutate(
      { currentPassword, newPassword },
      {
        onSuccess: () => {
          toast.success(t("settings.passwordChanged"))
          setCurrentPassword("")
          setNewPassword("")
          setConfirmPassword("")
        },
        onError: (err) => setError(errorMessage(err)),
      },
    )
  }

  return (
    <Card>
      <CardHeader>
        <CardTitle>{t("settings.changePassword")}</CardTitle>
        <CardDescription>{t("settings.changePasswordDescription")}</CardDescription>
      </CardHeader>
      <CardContent>
        <form onSubmit={handleSubmit} className="max-w-sm space-y-4">
          <div className="space-y-2">
            <Label htmlFor="currentPassword">{t("settings.currentPassword")}</Label>
            <Input
              id="currentPassword"
              type="password"
              autoComplete="current-password"
              value={currentPassword}
              onChange={(e) => setCurrentPassword(e.target.value)}
              required
            />
          </div>
          <div className="space-y-2">
            <Label htmlFor="newPassword">{t("settings.newPassword")}</Label>
            <Input
              id="newPassword"
              type="password"
              autoComplete="new-password"
              value={newPassword}
              onChange={(e) => setNewPassword(e.target.value)}
              required
            />
          </div>
          <div className="space-y-2">
            <Label htmlFor="confirmPassword">{t("auth.confirmPassword")}</Label>
            <Input
              id="confirmPassword"
              type="password"
              autoComplete="new-password"
              value={confirmPassword}
              onChange={(e) => setConfirmPassword(e.target.value)}
              required
            />
          </div>
          {error && (
            <p role="alert" className="text-sm text-destructive">
              {error}
            </p>
          )}
          <Button type="submit" disabled={changePassword.isPending}>
            {t("settings.changePassword")}
          </Button>
        </form>
      </CardContent>
    </Card>
  )
}
