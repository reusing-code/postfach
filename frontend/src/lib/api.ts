const BASE = "/api/v1"
const TOKEN_KEY = "token"
export const USER_KEY = "user"

export function getToken(): string | null {
  return localStorage.getItem(TOKEN_KEY)
}

export function setToken(token: string): void {
  localStorage.setItem(TOKEN_KEY, token)
}

export function clearToken(): void {
  localStorage.removeItem(TOKEN_KEY)
}

export function clearSession(): void {
  clearToken()
  localStorage.removeItem(USER_KEY)
}

export class ApiError extends Error {
  status: number
  // Stable machine-readable code of the endpoint, when it sends one.
  code?: string
  // The parsed error body, for endpoints that send fields beyond error/code.
  body: Record<string, unknown>

  constructor(status: number, message: string, code?: string, body: Record<string, unknown> = {}) {
    super(message)
    this.name = "ApiError"
    this.status = status
    this.code = code
    this.body = body
  }
}

export interface SendOptions {
  json?: unknown
  form?: FormData
  // false: a 401 is an ordinary error (wrong credentials on login and
  // register) instead of an expired session.
  redirectOnUnauthorized?: boolean
}

// send is the one place that talks to the API: auth header, body encoding,
// the expired-session redirect and ApiError for every non-2xx answer.
export async function send(method: string, path: string, options: SendOptions = {}): Promise<Response> {
  const { json, form, redirectOnUnauthorized = true } = options
  const headers: Record<string, string> = {}
  if (json !== undefined) {
    headers["Content-Type"] = "application/json"
  }
  const token = getToken()
  if (token) {
    headers["Authorization"] = `Bearer ${token}`
  }

  const res = await fetch(`${BASE}${path}`, {
    method,
    headers,
    body: form ?? (json !== undefined ? JSON.stringify(json) : undefined),
  })

  if (res.status === 401 && redirectOnUnauthorized) {
    clearSession()
    window.location.href = "/login"
    throw new ApiError(401, "unauthorized")
  }

  if (!res.ok) {
    const data = await res.json().catch(() => ({}))
    throw new ApiError(res.status, data.error ?? res.statusText, data.code, data)
  }

  return res
}

export async function sendJson<T>(method: string, path: string, options?: SendOptions): Promise<T> {
  const res = await send(method, path, options)
  if (res.status === 204) return undefined as T
  return res.json()
}

export function get<T>(path: string): Promise<T> {
  return sendJson<T>("GET", path)
}

export function post<T>(path: string, body: unknown): Promise<T> {
  return sendJson<T>("POST", path, { json: body })
}

export function put<T>(path: string, body: unknown): Promise<T> {
  return sendJson<T>("PUT", path, { json: body })
}

export async function del(path: string): Promise<void> {
  await send("DELETE", path)
}

export function delJson<T>(path: string): Promise<T> {
  return sendJson<T>("DELETE", path)
}

export function postForm<T>(path: string, body: FormData): Promise<T> {
  return sendJson<T>("POST", path, { form: body })
}

export async function getBlob(path: string): Promise<Blob> {
  const res = await send("GET", path)
  return res.blob()
}

// filenameFrom reads the file name of a Content-Disposition header:
// filename*=UTF-8''… (RFC 5987), else filename="…" or filename=token.
export function filenameFrom(disposition: string): string | undefined {
  const extended = /filename\*=(?:UTF-8|utf-8)''([^;]+)/.exec(disposition)?.[1]
  if (extended) {
    try {
      return decodeURIComponent(extended.trim())
    } catch {
      // fall through to the plain parameter
    }
  }
  const quoted = /filename="([^"]*)"/.exec(disposition)?.[1]
  if (quoted) return quoted
  return /filename=([^;\s]+)/.exec(disposition)?.[1]
}

// apiUrl is the URL of an API path, for links the browser follows itself.
export function apiUrl(path: string): string {
  return `${BASE}${path}`
}

// saveFromUrl lets the browser download url itself, streamed to disk by its
// download manager instead of held in memory; the server names the file. A
// failed request shows as a failed download, not as a page.
export function saveFromUrl(url: string): void {
  const link = document.createElement("a")
  link.href = url
  link.download = ""
  document.body.append(link)
  link.click()
  link.remove()
}

// download fetches path with the session's token (never a token in a URL)
// and saves the response as a file.
export async function download(path: string, fallbackFilename: string): Promise<void> {
  const res = await send("GET", path)
  const filename = filenameFrom(res.headers.get("Content-Disposition") ?? "") || fallbackFilename
  const url = URL.createObjectURL(await res.blob())
  const link = document.createElement("a")
  link.href = url
  link.download = filename
  // Firefox needs the link in the document; revoking right after click()
  // can cancel the download in some browsers.
  document.body.append(link)
  link.click()
  link.remove()
  setTimeout(() => URL.revokeObjectURL(url), 1000)
}
