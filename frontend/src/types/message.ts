export interface Address {
  name: string
  address: string
}

export interface LocationRef {
  accountId: string
  accountName: string
  folder: string
}

export interface MessageHit {
  id: number
  date: string
  from: Address
  to: Address[]
  subject: string
  snippet: string
  hasAttachments: boolean
  size: number
  locations: LocationRef[]
}

export interface SearchResponse {
  items: MessageHit[]
  total: number
  page: number
  pageSize: number
}

export interface ArchiveFolder {
  accountId: string
  accountName: string
  folder: string
  messages: number
}

export interface MessageLocation {
  accountId: string
  accountName: string
  kind: "imap" | "import"
  folder: string
  uidValidity?: number
  uid?: number
  fileName?: string
  firstSeenAt: string
}

export interface MessageAttachment {
  partId: string
  fileName: string
  contentType: string
  size: number
  inline: boolean
}

export interface MessageDetail {
  id: number
  messageId: string
  date: string
  from: Address
  to: Address[]
  cc: Address[]
  replyTo: Address[]
  subject: string
  size: number
  broken: boolean
  locations: MessageLocation[]
  attachments: MessageAttachment[]
  text: string
  textTruncated: boolean
  html: string
  remoteContentBlocked: number
}
