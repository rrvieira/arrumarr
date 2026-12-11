/** Mirrors library.Kind in the Go code. */
export type Kind = 'movie' | 'season' | 'series'

/** Mirrors library.DeletionStatus in the Go code. */
export type DeletionStatus = 'queued' | 'deleting' | 'deleted' | 'skipped' | 'failed'

/** Mirrors library.ActionKind in the Go code. */
export type ActionKind = 'unmonitor' | 'delete'

/** How things stand. */
export interface Status {
  /** False until Plex, Radarr and Sonarr are set up. */
  configured: boolean
  /** Whether suggestions are told on Telegram. */
  notifications: boolean
  /** The household, as last obtained from plex.tv. */
  members: string[]
  scan: {
    scanning: boolean
    /** When the scan the suggestions come from started. */
    scannedAt?: string
    next?: string
    /** Why the last scan failed, if it did. */
    error?: string
  }
  watcher: {
    /** When the latest play handled was made. */
    handledUntil?: string
    /** When Plex's history was last read through, and when it is read next. */
    checkedAt?: string
    next?: string
    /** When unmonitoring started failing, and why it last did. */
    failingSince?: string
    error?: string
  }
}

/** What a member played of an item. */
export interface Viewing {
  name: string
  /** Episodes played: 1 or 0 for a movie. */
  played: number
  /** Whether that is all of them. */
  watched: boolean
  lastPlayed?: string
}

export interface Suggestion {
  /** E.g. "movie:603" or "season:383203:3". */
  key: string
  kind: 'movie' | 'season'
  title: string
  year: number
  /** 0 for a movie. */
  season: number
  posterUrl: string
  /** Bytes freed by deleting it. */
  size: number
  /** 1 for a movie. */
  episodes: number
  lastPlayed: string
  viewings: Viewing[]
  /** When it was last postponed, if ever. */
  postponedAt?: string
  /** Why deleting it last failed, if it did. */
  failure?: { at: string; error: string }
}

export interface Deletion {
  id: number
  key: string
  kind: Kind
  title: string
  size: number
  status: DeletionStatus
  /** Why it was skipped, or failed. */
  error?: string
  queuedAt: string
  startedAt?: string
  finishedAt?: string
}

export interface List {
  /** Null before the first scan. */
  scannedAt: string | null
  /** Those that free the most first. */
  suggestions: Suggestion[]
  /** Queued and under way, then finished in the last day, in the order queued. */
  queue: Deletion[]
  /** The series Sonarr has nothing left to do with: ended, with no file and
   *  no episode monitored. By title. */
  emptySeries: EmptySeries[]
  /** Those of the library, as last read: none before. */
  disks: Disk[]
  /** Bytes of free space below which a disk is low: 0 for never. */
  lowSpace: number
}

/** A disk that holds the library, or part of it, as Radarr and Sonarr see
 *  it. */
export interface Disk {
  /** Bytes. */
  free: number
  total: number
  /** What it holds: Radarr's root folders, Sonarr's. */
  movies: boolean
  tv: boolean
  /** Whether it has less free space than lowSpace. */
  low: boolean
}

export interface EmptySeries {
  /** E.g. "series:383203". */
  key: string
  title: string
  year: number
  posterUrl: string
  /** Its seasons, but the specials. */
  seasons: number
}

export interface Decision {
  key: string
  kind: Kind
  title: string
  at: string
  /** When a postponed item may come back. */
  until?: string
}

export interface Decisions {
  kept: Decision[]
  postponed: Decision[]
}

export interface Action {
  id: number
  kind: ActionKind
  key: string
  title: string
  /** Who played what was unmonitored. */
  member?: string
  /** What a deletion freed. */
  size?: number
  at: string
}

export interface History {
  /** Newest first. */
  actions: Action[]
  more: boolean
  /** What the deletions freed in all. */
  freed: number
}

/** Mirrors settings.Settings in the Go code. Credentials are always empty as
 *  received; left empty, the saved ones are kept. */
export interface Settings {
  plex: { url: string; token: string }
  radarr: Service
  sonarr: Service
  telegram: {
    token: string
    chatId: string
    /** Empty for none. */
    topicId: string
    /** Where the notifications link to. */
    pageUrl: string
  }
  rules: Rules
}

export interface Service {
  url: string
  apiKey: string
}

export interface Rules {
  /** How often Plex's history is read, to unmonitor what was watched. */
  watchIntervalMinutes: number
  idleDays: number
  postponeDays: number
  notifyIntervalDays: number
  warnAfterDays: number
  /** The free space, in TB, below which a disk is low: 0 for never. */
  lowSpaceTB: number
}

/** What is missing or invalid, by field: its path, e.g. "radarr.url". */
export type Problems = Record<string, string>

export interface SettingsState {
  settings: Settings
  /** Which credentials are set, by field. */
  secrets: Record<string, boolean>
  /** What keeps the saved settings from being used. */
  problems: Problems
}

export interface PlexServer {
  name: string
  version: string
  members: string[]
}

export class ApiError extends Error {
  status: number
  /** What is wrong with what was sent, by field, if that is why. */
  problems?: Problems

  constructor(status: number, message: string, problems?: Problems) {
    super(message)
    this.status = status
    this.problems = problems
  }
}

interface RequestOptions {
  signal?: AbortSignal
  /** Sent as JSON. */
  body?: unknown
}

async function request<T>(method: string, url: string, { signal, body }: RequestOptions = {}): Promise<T> {
  const init: RequestInit = { method, signal }
  if (body !== undefined) {
    init.headers = { 'Content-Type': 'application/json' }
    init.body = JSON.stringify(body)
  }
  const res = await fetch(url, init)
  if (!res.ok) {
    const text = await res.text()
    let message = text.trim() || res.statusText
    let problems: Problems | undefined
    try {
      const data = JSON.parse(text) as { error?: string; problems?: Problems }
      message = data.error ?? message
      problems = data.problems
    } catch {
      // Not a JSON error, e.g. from a proxy: keep the text.
    }
    throw new ApiError(res.status, message, problems)
  }
  return (res.status === 204 ? undefined : await res.json()) as T
}

export const fetchStatus = (signal?: AbortSignal) => request<Status>('GET', '/api/status', { signal })

/** Scans the library now, and resolves once done. */
export const refresh = () => request<Status>('POST', '/api/refresh')

export const fetchList = (signal?: AbortSignal) => request<List>('GET', '/api/suggestions', { signal })

/** Queues suggestions for deletion, and empty series for removal from
 *  Sonarr, in that order. */
export const deleteItems = (keys: string[]) => request<List>('POST', '/api/suggestions/delete', { body: { keys } })

export const postpone = (keys: string[]) => request<List>('POST', '/api/suggestions/postpone', { body: { keys } })

/** Keeps a suggestion forever, or its whole series. */
export const keep = (key: string, series: boolean) => request<List>('POST', '/api/suggestions/keep', { body: { key, series } })

/** Removes a deletion from the queue, unless it started. */
export const unqueue = (id: number) => request<List>('DELETE', `/api/queue/${id}`)

export const fetchDecisions = (signal?: AbortSignal) => request<Decisions>('GET', '/api/decisions', { signal })

export const unkeep = (key: string) => request<Decisions>('DELETE', `/api/kept/${encodeURIComponent(key)}`)

export const unpostpone = (key: string) => request<Decisions>('DELETE', `/api/postponed/${encodeURIComponent(key)}`)

export function fetchHistory(kind: ActionKind | '', before: number | undefined, signal?: AbortSignal) {
  const q = new URLSearchParams()
  if (kind) q.set('kind', kind)
  if (before) q.set('before', String(before))
  return request<History>('GET', `/api/history?${q}`, { signal })
}

export const fetchSettings = (signal?: AbortSignal) => request<SettingsState>('GET', '/api/settings', { signal })

/** Saves the settings. Fails with problems when some are missing or invalid. */
export const saveSettings = (settings: Settings) => request<SettingsState>('PUT', '/api/settings', { body: settings })

/** Reaches Plex and plex.tv; an empty token stands for the saved one. */
export const testPlex = (plex: Settings['plex']) => request<PlexServer>('POST', '/api/settings/plex/test', { body: plex })

/** A sign-in to plex.tv under way: the owner lets it at url. */
export interface PlexSignIn {
  id: number
  url: string
  expiresAt: string
}

/** Asks plex.tv for a PIN, for the owner to let Arrumarr sign in with. */
export const startPlexSignIn = () => request<PlexSignIn>('POST', '/api/settings/plex/signin')

/** Whether the owner let it sign in, and, once they did, the token it got.
 *  Fails with status 410 once the sign-in expired. */
export const checkPlexSignIn = (id: number) =>
  request<{ done: boolean; token?: string; account?: string }>('GET', `/api/settings/plex/signin/${id}`)

/** Reaches Radarr or Sonarr; an empty API key stands for the saved one. */
export const testService = (name: 'radarr' | 'sonarr', svc: Service) =>
  request<{ version: string }>('POST', `/api/settings/${name}/test`, { body: svc })

/** Sends a test message; an empty token stands for the saved one. */
export const testTelegram = (telegram: Settings['telegram']) =>
  request<void>('POST', '/api/settings/telegram/test', { body: telegram })
