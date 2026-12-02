import { CircleAlert, Clapperboard, Clock, Pin, RotateCw, Tv, Undo2 } from 'lucide-react'
import { useEffect, useState } from 'react'
import { ApiError, fetchDecisions, unkeep, unpostpone, type Decision, type Decisions } from '../api'
import { formatDate } from '../format'
import type { Notice } from '../notice'
import { State } from './State'

/** The items kept forever, and those postponed, with a way to undo either. */
export function KeptPage({ onNotice }: { onNotice: (n: Notice) => void }) {
  const [decisions, setDecisions] = useState<Decisions | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [loads, setLoads] = useState(0)
  const [busy, setBusy] = useState(false)

  useEffect(() => {
    const ctrl = new AbortController()
    fetchDecisions(ctrl.signal)
      .then((d) => {
        setDecisions(d)
        setError(null)
      })
      .catch((err: Error) => {
        if (!ctrl.signal.aborted) setError(err.message)
      })
    return () => ctrl.abort()
  }, [loads])

  const undo = async (action: () => Promise<Decisions>, done: string) => {
    setBusy(true)
    try {
      setDecisions(await action())
      onNotice({ text: done })
    } catch (err) {
      onNotice({ text: (err as ApiError).message, failed: true })
      setLoads((n) => n + 1)
    } finally {
      setBusy(false)
    }
  }

  if (!decisions) {
    return error ? (
      <State icon={<CircleAlert size={40} />} title="Couldn't load what is kept">
        <p>{error}</p>
        <div className="state-actions">
          <button type="button" className="btn" onClick={() => setLoads((n) => n + 1)}>
            <RotateCw size={16} aria-hidden /> Retry
          </button>
        </div>
      </State>
    ) : null
  }
  if (decisions.kept.length === 0 && decisions.postponed.length === 0) {
    return (
      <State icon={<Pin size={40} />} title="Nothing kept or postponed">
        <p>What you keep forever, or postpone, among the suggestions shows here, to undo.</p>
      </State>
    )
  }

  return (
    <>
      <section className="panel" aria-labelledby="kept-title">
        <h2 id="kept-title">
          <Pin size={16} aria-hidden /> Kept forever
        </h2>
        <p className="section-hint">Never suggested, whoever watches them. A series kept counts its future seasons too.</p>
        {decisions.kept.length === 0 ? (
          <p className="muted small">Nothing.</p>
        ) : (
          <ul className="rows">
            {decisions.kept.map((d) => (
              <Row key={d.key} decision={d} note={`kept on ${formatDate(d.at)}`} disabled={busy}
                onUndo={() => void undo(() => unkeep(d.key), `“${d.title}” can be suggested again.`)} />
            ))}
          </ul>
        )}
      </section>

      <section className="panel" aria-labelledby="postponed-title">
        <h2 id="postponed-title">
          <Clock size={16} aria-hidden /> Postponed
        </h2>
        <p className="section-hint">Off the list until the date shown, then back if it still meets the conditions.</p>
        {decisions.postponed.length === 0 ? (
          <p className="muted small">Nothing.</p>
        ) : (
          <ul className="rows">
            {decisions.postponed.map((d) => (
              <Row key={d.key} decision={d} note={`postponed on ${formatDate(d.at)}, back on ${formatDate(d.until!)}`} disabled={busy}
                onUndo={() => void undo(() => unpostpone(d.key), `“${d.title}” is back among the suggestions, if it still is one.`)} />
            ))}
          </ul>
        )}
      </section>
    </>
  )
}

interface RowProps {
  decision: Decision
  note: string
  disabled: boolean
  onUndo: () => void
}

function Row({ decision: d, note, disabled, onUndo }: RowProps) {
  const Icon = d.kind === 'movie' ? Clapperboard : Tv
  return (
    <li className="row">
      <Icon size={16} className="muted" aria-hidden />
      <div className="row-text">
        <span className="row-title">
          {d.title}
          {d.kind === 'series' && <span className="badge">Whole series</span>}
        </span>
        <span className="muted small">{note}</span>
      </div>
      <button type="button" className="btn small" disabled={disabled} onClick={onUndo}>
        <Undo2 size={14} aria-hidden /> Undo
      </button>
    </li>
  )
}
