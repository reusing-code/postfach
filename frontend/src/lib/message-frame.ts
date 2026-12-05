// frameCSP is the policy of the message document: no scripts, no remote
// loads except https images after the per-message opt-in, no frames, forms
// or base URL. The sandbox has no allow-scripts and no allow-same-origin.
export function frameCSP(remote: boolean): string {
  return `default-src 'none'; img-src data:${remote ? " https:" : ""}; style-src 'unsafe-inline'; font-src 'none'; frame-src 'none'; form-action 'none'; base-uri 'none'`
}

export function frameDocument(html: string, remote: boolean): string {
  return (
    `<!doctype html><html><head><meta charset="utf-8">` +
    `<meta http-equiv="Content-Security-Policy" content="${frameCSP(remote)}">` +
    `<base target="_blank"><style>body{margin:0;padding:12px;font-family:system-ui,sans-serif;overflow-wrap:anywhere}img{max-width:100%;height:auto}table{max-width:100%}</style>` +
    `</head><body>${html}</body></html>`
  )
}
