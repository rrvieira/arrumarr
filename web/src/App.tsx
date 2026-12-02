import { Broom, CircleAlert, History as HistoryIcon, ListChecks, Pin, RotateCw, SettingsIcon, Trash2, X, type LucideIcon } from 'lucide-react'
import { useCallback, useEffect, useRef, useState, type MouseEvent, type ReactNode } from 'react'
import { ApiError, fetchList, fetchStatus, refresh, type List, type Status } from './api'
import { DeletionsPage } from './components/DeletionsPage'
import { HistoryPage } from './components/HistoryPage'
import { KeptPage } from './components/KeptPage'
import { SettingsPage } from './components/SettingsPage'
import { SuggestionsPage } from './components/SuggestionsPage'
import { State } from './components/State'
import { isActive } from './deletion'
import { formatWhen } from './format'
import type { Notice } from './notice'

type Tab = 'suggestions' | 'deletions' | 'kept' | 'history' | 'settings'

/** The browser URL is the tab shown; Telegram links to the suggestions. */
const TABS: { tab: Tab; path: string; label: string; icon: LucideIcon }[] = [
  { tab: 'suggestions', path: '/', label: 'Suggestions', icon: ListChecks },
  { tab: 'deletions', path: '/deletions', label: 'Deletions', icon: Trash2 },
  { tab: 'kept', path: '/kept', label: 'Kept', icon: Pin },
  { tab: 'history', path: '/history', label: 'History', icon: HistoryIcon },
  { tab: 'settings', path: '/settings', label: 'Settings', icon: SettingsIcon },
]

function readTab(): Tab {
  const path = window.location.pathname.replace(/\/+$/, '') || '/'
  return TABS.find((t) => t.path === path)?.tab ?? 'suggestions'
}

const NOTICE_MS = 8000

/** How often the page reloads while shown: plays and scans happen on their
 *  own. */
const RELOAD_MS = 60_000
/** How often it reloads while deletions or a scan are under way. */
const BUSY_MS = 2_000

/** True for a click the app should handle itself, rather than letting the
 *  browser open the link in a new tab or window. */
const isPlainClick = (ev: MouseEvent) => ev.button === 0 && !ev.metaKey && !ev.ctrlKey && !ev.shiftKey && !ev.altKey

export default function App() {
  const [tab, setTab] = useState(readTab)
  const [status, setStatus] = useState<Status | null>(null)
  const [list, setList] = useState<List | null>(null)
  const [error, setError] = useState<Error | null>(null)
  const [reloads, setReloads] = useState(0)
  const [refreshing, setRefreshing] = useState(false)
  const [notice, setNotice] = useState<Notice | null>(null)
  // Whether the settings shown have changes not saved yet.
  const settingsDirty = useRef(false)
  const onSettingsDirty = useCallback((dirty: boolean) => {
    settingsDirty.current = dirty
  }, [])

  const open = useCallback((next: Tab) => {
    if (next !== 'settings' && settingsDirty.current && !window.confirm('Discard the changes to the settings?')) return
    const path = TABS.find((t) => t.tab === next)!.path
    if (window.location.pathname !== path) history.pushState(null, '', path)
    setTab(next)
    window.scrollTo(0, 0)
  }, [])

  const reload = useCallback(() => setReloads((n) => n + 1), [])

  const waiting = list?.queue.filter(isActive).length ?? 0
  const busy = !!status?.scan.scanning || waiting > 0
  useEffect(() => {
    const onPopState = () => setTab(readTab())
    const onVisible = () => {
      if (document.visibilityState === 'visible') reload()
    }
    const timer = setInterval(() => {
      if (document.visibilityState === 'visible') reload()
    }, busy ? BUSY_MS : RELOAD_MS)
    window.addEventListener('popstate', onPopState)
    document.addEventListener('visibilitychange', onVisible)
    return () => {
      clearInterval(timer)
      window.removeEventListener('popstate', onPopState)
      document.removeEventListener('visibilitychange', onVisible)
    }
  }, [reload, busy])

  useEffect(() => {
    const ctrl = new AbortController()
    fetchStatus(ctrl.signal)
      .then((st) => {
        setStatus(st)
        if (!st.configured) {
          setList(null)
          return
        }
        return fetchList(ctrl.signal).then((l) => {
          setList(l)
          setError(null)
        })
      })
      .catch((err: Error) => {
        if (!ctrl.signal.aborted) setError(err)
      })
    return () => ctrl.abort()
  }, [reloads])

  useEffect(() => {
    if (!notice) return
    const timer = setTimeout(() => setNotice(null), NOTICE_MS)
    return () => clearTimeout(timer)
  }, [notice])

  const count = list?.suggestions.length ?? 0
  useEffect(() => {
    document.title = count > 0 ? `(${count}) Arrumarr` : 'Arrumarr'
  }, [count])

  const scanNow = async () => {
    setRefreshing(true)
    try {
      setStatus(await refresh())
      reload()
    } catch (err) {
      setNotice({ text: `Couldn't scan: ${(err as ApiError).message}`, failed: true })
    } finally {
      setRefreshing(false)
    }
  }

  let content: ReactNode
  if (tab === 'settings') {
    content = (
      <SettingsPage
        onDirtyChange={onSettingsDirty}
        onSaved={() => {
          setNotice({ text: 'Settings saved.' })
          reload()
        }}
      />
    )
  } else if (status && !status.configured) {
    content = (
      <State icon={<Broom size={40} />} title="Arrumarr isn't set up yet">
        <p>It needs to reach Plex, Radarr and Sonarr before it can unmonitor or suggest anything.</p>
        <div className="state-actions">
          <button type="button" className="btn primary" onClick={() => open('settings')}>
            <SettingsIcon size={16} aria-hidden /> Settings
          </button>
        </div>
      </State>
    )
  } else if (tab === 'kept') {
    content = <KeptPage onNotice={setNotice} />
  } else if (tab === 'history') {
    content = <HistoryPage />
  } else if (!list && error) {
    content = (
      <State icon={<CircleAlert size={40} />} title="Couldn't load the suggestions">
        <p>{error.message}</p>
        <div className="state-actions">
          <button type="button" className="btn" onClick={reload}>
            <RotateCw size={16} aria-hidden /> Retry
          </button>
        </div>
      </State>
    )
  } else if (list) {
    content =
      tab === 'deletions' ? (
        <DeletionsPage list={list} onList={setList} onNotice={setNotice} />
      ) : (
        <SuggestionsPage list={list} onList={setList} onNotice={setNotice} onReload={reload} onOpenDeletions={() => open('deletions')} />
      )
  }

  return (
    <div className="app">
      <header className="topbar">
        <a
          className="brand"
          href="/"
          onClick={(ev) => {
            if (isPlainClick(ev)) {
              ev.preventDefault()
              open('suggestions')
            }
          }}
        >
          <Broom size={22} aria-hidden />
          <span>Arrumarr</span>
        </a>
        <nav className="tabs" aria-label="Pages">
          {TABS.map(({ tab: t, path, label, icon: Icon }) => (
            <a
              key={t}
              href={path}
              className="tab"
              aria-current={tab === t ? 'page' : undefined}
              onClick={(ev) => {
                if (isPlainClick(ev)) {
                  ev.preventDefault()
                  open(t)
                }
              }}
            >
              <Icon size={16} aria-hidden />
              <span className="tab-label">{label}</span>
              {t === 'suggestions' && count > 0 && <span className="count">{count}</span>}
              {t === 'deletions' && waiting > 0 && <span className="count">{waiting}</span>}
            </a>
          ))}
        </nav>
      </header>

      {status?.configured && tab !== 'settings' && (
        <StatusBar status={status} refreshing={refreshing || status.scan.scanning} onRefresh={scanNow} />
      )}

      {notice && (
        <div className={`notice${notice.failed ? ' error' : ''}`} role="status">
          <span>{notice.text}</span>
          <button type="button" className="icon-btn" aria-label="Dismiss" onClick={() => setNotice(null)}>
            <X size={16} />
          </button>
        </div>
      )}
      {list && error && (tab === 'suggestions' || tab === 'deletions') && (
        <div className="notice error" role="status">
          <span>Couldn't reload: {error.message}</span>
        </div>
      )}

      <main>{content}</main>
    </div>
  )
}

interface StatusBarProps {
  status: Status
  refreshing: boolean
  onRefresh: () => void
}

/** When the library was scanned, how far the plays were handled, and what
 *  fails. */
function StatusBar({ status, refreshing, onRefresh }: StatusBarProps) {
  const { scan, watcher } = status
  const parts: string[] = []
  if (scan.scannedAt) parts.push(`Scanned ${formatWhen(scan.scannedAt)}`)
  else if (!scan.error) parts.push('Scanning the library…')
  if (watcher.handledUntil) parts.push(`plays handled up to ${formatWhen(watcher.handledUntil)}`)
  if (watcher.next && !watcher.failingSince) parts.push(`next read ${formatWhen(watcher.next)}`)
  if (status.members.length > 0) parts.push(`household: ${status.members.join(', ')}`)
  return (
    <>
      <div className="statusbar">
        <span className="status-text">{parts.join(' · ')}</span>
        <button type="button" className="btn small" disabled={refreshing} onClick={onRefresh}>
          <RotateCw size={14} className={refreshing ? 'spin' : undefined} aria-hidden /> {refreshing ? 'Scanning…' : 'Scan now'}
        </button>
      </div>
      {watcher.failingSince && (
        <div className="notice error" role="alert">
          <span>
            Can't unmonitor what was watched since {formatWhen(watcher.failingSince)}: {watcher.error}. Trying again every few
            minutes.
          </span>
        </div>
      )}
      {scan.error && (
        <div className="notice error" role="alert">
          <span>
            The last scan failed: {scan.error}.{scan.scannedAt ? ' The suggestions are those of the scan before.' : ''}
          </span>
        </div>
      )}
    </>
  )
}
