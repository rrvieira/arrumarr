import { CircleAlert, EyeOff, History as HistoryIcon, RotateCw, Trash2 } from 'lucide-react'
import { useEffect, useState } from 'react'
import { fetchHistory, type Action, type ActionKind, type History } from '../api'
import { formatSize, formatWhen } from '../format'
import { State } from './State'

const FILTERS: [ActionKind | '', string][] = [
  ['', 'All'],
  ['unmonitor', 'Unmonitored'],
  ['delete', 'Deleted'],
]

/** What Arrumarr did: what it unmonitored as it was watched, and what it
 *  deleted, newest first. */
export function HistoryPage() {
  const [kind, setKind] = useState<ActionKind | ''>('')
  const [history, setHistory] = useState<History | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [loads, setLoads] = useState(0)
  const [loadingMore, setLoadingMore] = useState(false)

  useEffect(() => {
    const ctrl = new AbortController()
    fetchHistory(kind, undefined, ctrl.signal)
      .then((h) => {
        setHistory(h)
        setError(null)
      })
      .catch((err: Error) => {
        if (!ctrl.signal.aborted) setError(err.message)
      })
    return () => ctrl.abort()
  }, [kind, loads])

  const more = async () => {
    if (!history) return
    setLoadingMore(true)
    try {
      const next = await fetchHistory(kind, history.actions[history.actions.length - 1].id)
      setHistory({ ...next, actions: [...history.actions, ...next.actions] })
    } catch (err) {
      setError((err as Error).message)
    } finally {
      setLoadingMore(false)
    }
  }

  return (
    <>
      <div className="list-head">
        <div className="chips" role="group" aria-label="Show">
          {FILTERS.map(([k, label]) => (
            <button key={k} type="button" className="chip" aria-pressed={kind === k} onClick={() => setKind(k)}>
              {label}
            </button>
          ))}
        </div>
        {history && history.freed > 0 && <span className="list-total">{formatSize(history.freed)} freed in all</span>}
      </div>

      {!history && error ? (
        <State icon={<CircleAlert size={40} />} title="Couldn't load the history">
          <p>{error}</p>
          <div className="state-actions">
            <button type="button" className="btn" onClick={() => setLoads((n) => n + 1)}>
              <RotateCw size={16} aria-hidden /> Retry
            </button>
          </div>
        </State>
      ) : history && history.actions.length === 0 ? (
        <State icon={<HistoryIcon size={40} />} title="Nothing yet">
          <p>What is unmonitored as the household watches it, and what you delete, shows here.</p>
        </State>
      ) : (
        history && (
          <section className="panel">
            <ul className="rows">
              {history.actions.map((a) => (
                <ActionRow key={a.id} action={a} />
              ))}
            </ul>
            {history.more && (
              <button type="button" className="btn more" disabled={loadingMore} onClick={more}>
                {loadingMore ? 'Loading…' : 'Show older'}
              </button>
            )}
          </section>
        )
      )}
    </>
  )
}

function ActionRow({ action: a }: { action: Action }) {
  const deleted = a.kind === 'delete'
  return (
    <li className="row">
      {deleted ? <Trash2 size={16} className="danger" aria-hidden /> : <EyeOff size={16} className="muted" aria-hidden />}
      <div className="row-text">
        <span className="row-title">{a.title}</span>
        <span className="muted small">
          {!deleted
            ? `Unmonitored, watched by ${a.member}`
            : a.key.startsWith('series:')
              ? 'Removed from Sonarr: it had ended, with nothing on disk or monitored'
              : `Deleted, freeing ${formatSize(a.size ?? 0)}`}{' '}
          · {formatWhen(a.at)}
        </span>
      </div>
    </li>
  )
}
