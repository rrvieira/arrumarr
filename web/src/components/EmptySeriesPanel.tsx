import { Trash2, Tv } from 'lucide-react'
import type { EmptySeries } from '../api'
import { plural } from '../format'

interface Props {
  series: EmptySeries[]
  disabled: boolean
  /** Asks to remove those series from Sonarr. */
  onRemove: (series: EmptySeries[]) => void
}

/** The series Sonarr has nothing left to do with, to remove from it. */
export function EmptySeriesPanel({ series, disabled, onRemove }: Props) {
  if (series.length === 0) return null
  return (
    <section className="panel" aria-labelledby="empty-title">
      <h2 id="empty-title">
        <Tv size={16} aria-hidden /> Empty series in Sonarr
        {series.length > 1 && (
          <button type="button" className="btn small danger push-right" disabled={disabled} onClick={() => onRemove(series)}>
            <Trash2 size={14} aria-hidden /> Remove all
          </button>
        )}
      </h2>
      <p className="section-hint">
        They ended, have nothing on disk, and no episode monitored: Sonarr has nothing left to do with them. A series just added
        has its episodes monitored, so it isn't one.
      </p>
      <ul className="rows">
        {series.map((s) => (
          <li key={s.key} className="row">
            <Tv size={16} className="muted" aria-hidden />
            <div className="row-text">
              <span className="row-title">
                {s.title}
                {s.year > 0 && <span className="muted"> ({s.year})</span>}
              </span>
              <span className="muted small">{plural(s.seasons, 'season')}</span>
            </div>
            <button type="button" className="btn small danger" disabled={disabled} onClick={() => onRemove([s])}>
              <Trash2 size={14} aria-hidden /> Remove
            </button>
          </li>
        ))}
      </ul>
    </section>
  )
}
