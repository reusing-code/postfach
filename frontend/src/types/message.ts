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
