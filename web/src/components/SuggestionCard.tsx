import { CircleAlert, CircleCheck, Clock, Pin, Trash2 } from 'lucide-react'
import type { Suggestion, Viewing } from '../api'
import { formatAgo, formatDate, formatSize } from '../format'
import { Poster } from './Poster'

interface Props {
  suggestion: Suggestion
  selected: boolean
  disabled: boolean
  onSelect: () => void
  onDelete: () => void
  onPostpone: () => void
  /** Keeps the item, or its whole series. */
  onKeep: (series: boolean) => void
}

/** A suggestion, with who watched it and when, to decide on. */
export function SuggestionCard({ suggestion: s, selected, disabled, onSelect, onDelete, onPostpone, onKeep }: Props) {
  const checkboxId = `select-${s.key}`
  return (
    <article className={`card${selected ? ' selected' : ''}`}>
      <div className="card-poster">
        <Poster url={s.posterUrl} kind={s.kind} />
      </div>
      <div className="card-body">
        <div className="card-head">
          <input id={checkboxId} type="checkbox" className="select" checked={selected} onChange={onSelect} />
          <label htmlFor={checkboxId} className="card-title">
            {s.title}
            {s.year > 0 && <span className="muted"> ({s.year})</span>}
          </label>
          {s.kind === 'season' && <span className="badge">Season {s.season}</span>}
          <span className="size">{formatSize(s.size)}</span>
        </div>

        <p className="details">
          Last watched {formatAgo(s.lastPlayed)}
          {s.postponedAt && <> · postponed before, on {formatDate(s.postponedAt)}</>}
        </p>

        <ul className="viewings">
          {s.viewings.map((v) => (
            <ViewingLine key={v.name} viewing={v} episodes={s.episodes} kind={s.kind} />
          ))}
        </ul>

        {s.failure && (
          <p className="problem">
            <CircleAlert size={15} aria-hidden />
            <span>
              Couldn't delete it on {formatDate(s.failure.at)}: {s.failure.error}
            </span>
          </p>
        )}

        <div className="card-actions">
          <button type="button" className="btn small danger" disabled={disabled} onClick={onDelete}>
            <Trash2 size={14} aria-hidden /> Delete
          </button>
          <button type="button" className="btn small" disabled={disabled} onClick={onPostpone}>
            <Clock size={14} aria-hidden /> Postpone
          </button>
          <button type="button" className="btn small" disabled={disabled} onClick={() => onKeep(false)}>
            <Pin size={14} aria-hidden /> {s.kind === 'season' ? 'Keep season' : 'Keep'}
          </button>
          {s.kind === 'season' && (
            <button type="button" className="btn small" disabled={disabled} onClick={() => onKeep(true)}>
              <Pin size={14} aria-hidden /> Keep series
            </button>
          )}
        </div>
      </div>
    </article>
  )
}

/** What a member played: watched whole and when, or how much. */
function ViewingLine({ viewing: v, episodes, kind }: { viewing: Viewing; episodes: number; kind: string }) {
  if (v.watched) {
    return (
      <li className="viewing watched">
        <CircleCheck size={14} aria-hidden /> <b>{v.name}</b> watched it
        {v.lastPlayed && <span className="muted"> · last on {formatDate(v.lastPlayed)}</span>}
      </li>
    )
  }
  return (
    <li className="viewing">
      <span className="dot" aria-hidden /> <b>{v.name}</b>{' '}
      {kind === 'season' && v.played > 0 ? (
        <>
          watched {v.played}/{episodes} episodes
          {v.lastPlayed && <span className="muted"> · last on {formatDate(v.lastPlayed)}</span>}
        </>
      ) : (
        "didn't watch it"
      )}
    </li>
  )
}
