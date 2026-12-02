import { CircleAlert, CircleCheck, CircleSlash, Hourglass, LoaderCircle, X } from 'lucide-react'
import type { Deletion } from '../api'
import { formatSize, formatWhen } from '../format'

interface Props {
  queue: Deletion[]
  onRemove: (d: Deletion) => void
  disabled: boolean
}

/** The deletions queued and under way, one at a time, and how those of the
 *  last day ended. */
export function QueuePanel({ queue, onRemove, disabled }: Props) {
  if (queue.length === 0) return null
  const waiting = queue.filter((d) => d.status === 'queued' || d.status === 'deleting')
  return (
    <section className="queue" aria-labelledby="queue-title">
      <h2 id="queue-title">
        Deletions
        {waiting.length > 0 && (
          <span className="muted">
            {' '}
            · {waiting.length} to go, {formatSize(waiting.reduce((sum, d) => sum + d.size, 0))}
          </span>
        )}
      </h2>
      <ul>
        {queue.map((d) => (
          <li key={d.id} className={`queue-item ${d.status}`}>
            <StatusIcon status={d.status} />
            <div className="queue-text">
              <span className="queue-title">{d.title}</span>
              <span className="muted small">
                {formatSize(d.size)} · {describe(d)}
                {d.removeSeries && d.status !== 'deleted' && d.status !== 'skipped' && ' · then the series, if nothing of it is left'}
              </span>
              {d.error && <span className="queue-error small">{d.error}</span>}
            </div>
            {d.status === 'queued' && (
              <button type="button" className="icon-btn small" aria-label={`Take “${d.title}” out of the queue`} disabled={disabled} onClick={() => onRemove(d)}>
                <X size={15} />
              </button>
            )}
          </li>
        ))}
      </ul>
    </section>
  )
}

function describe(d: Deletion): string {
  switch (d.status) {
    case 'queued':
      return `queued ${formatWhen(d.queuedAt)}`
    case 'deleting':
      return 'deleting…'
    case 'deleted':
      return `deleted ${formatWhen(d.finishedAt!)}`
    case 'skipped':
      return `not deleted ${formatWhen(d.finishedAt!)}`
    case 'failed':
      return `failed ${formatWhen(d.finishedAt!)}: it is back among the suggestions`
  }
}

function StatusIcon({ status }: { status: Deletion['status'] }) {
  switch (status) {
    case 'queued':
      return <Hourglass size={16} className="muted" aria-label="Queued" />
    case 'deleting':
      return <LoaderCircle size={16} className="spin" aria-label="Deleting" />
    case 'deleted':
      return <CircleCheck size={16} className="ok" aria-label="Deleted" />
    case 'skipped':
      return <CircleSlash size={16} className="warn" aria-label="Not deleted" />
    case 'failed':
      return <CircleAlert size={16} className="danger" aria-label="Failed" />
  }
}
