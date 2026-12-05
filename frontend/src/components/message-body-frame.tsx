import { useTranslation } from "react-i18next"
import { frameDocument } from "@/lib/message-frame"

// MessageBodyFrame shows the server-sanitised HTML in a sandboxed frame.
// Links may open new tabs (allow-popups) outside the sandbox; nothing in the
// frame can run code or reach the app.
export function MessageBodyFrame({ html, remote }: { html: string; remote: boolean }) {
  const { t } = useTranslation()
  return (
    <iframe
      title={t("message.body")}
      sandbox="allow-popups allow-popups-to-escape-sandbox"
      srcDoc={frameDocument(html, remote)}
      referrerPolicy="no-referrer"
      className="h-[70vh] w-full rounded-md border bg-white"
    />
  )
}
