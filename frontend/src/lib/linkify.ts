export type TextPart = { type: "text"; text: string } | { type: "link"; text: string; href: string }

const url = /https?:\/\/[^\s<>"'`]+/gi
const trailing = /[.,;:!?)\]}'"»”’]+$/

// linkify splits plain text into text and http(s) link parts. Trailing
// punctuation is not part of a link; nothing else becomes a link.
export function linkify(text: string): TextPart[] {
  const parts: TextPart[] = []
  let last = 0
  for (const match of text.matchAll(url)) {
    const start = match.index
    let href = match[0]
    const cut = trailing.exec(href)
    if (cut) href = href.slice(0, href.length - cut[0].length)
    if (href.length <= "https://".length) continue
    if (start > last) parts.push({ type: "text", text: text.slice(last, start) })
    parts.push({ type: "link", text: href, href })
    last = start + href.length
  }
  if (last < text.length) parts.push({ type: "text", text: text.slice(last) })
  return parts
}
