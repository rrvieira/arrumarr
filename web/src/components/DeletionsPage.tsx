import { CircleAlert, CircleCheck, CircleSlash, Hourglass, LoaderCircle, Trash2, X } from 'lucide-react'
import { useState } from 'react'
import { ApiError, unqueue, type Deletion, type List } from '../api'
import { isActive } from '../deletion'
import { formatSize, formatWhen, plural } from '../format'
import type { Notice } from '../notice'
import { State } from './State'

interface Props {
  list: List
  /** Called with the list as an action left it. */
  onList: (list: List) => void
  onNotice: (n: Notice) => void
}

/** The deletions queued and under way, one at a time, in order, and how
 *  those of the last day ended. */
export function DeletionsPage({ list, onList, onNotice }: Props) {
  const [busy, setBusy] = useState(false)
  const waiting = list.queue.filter(isActive)
  // Latest first.
  const done = list.queue.filter((d) => !isActive(d)).reverse()

  const remove = async (d: Deletion) => {
    setBusy(true)
    try {
      onList(await unqueue(d.id))
      onNotice({ text: `“${d.title}” is out of the queue.` })
    } catch (err) {
      onNotice({ text: (err as ApiError).message, failed: true })
    } finally {
      setBusy(false)
    }
  }

  if (list.queue.length === 0) {
    return (
      <State icon={<Trash2 size={40} />} title="Nothing being deleted">
        <p>
          What you choose to delete among the suggestions is queued here, and deleted one item at a time. It stays here a day
          once done; the History keeps it.
        </p>
      </State>
    )
  }

  return (
    <>
      {waiting.length > 0 && (
        <section className="queue" aria-labelledby="queue-title">
          <h2 id="queue-title">
            Queue
            <span className="muted">
              {' '}
              · {waiting.length} to go, {formatSize(waiting.reduce((sum, d) => sum + d.size, 0))}
            </span>
          </h2>
          <ul>
            {waiting.map((d) => (
              <Row key={d.id} deletion={d} disabled={busy} onRemove={() => void remove(d)} />
            ))}
          </ul>
        </section>
      )}
      {done.length > 0 && (
        <section className="queue" aria-labelledby="done-title">
          <h2 id="done-title">
            Last day
            <span className="muted">
              {' '}
              · {plural(done.filter((d) => d.status === 'deleted').length, 'done', 'done')},{' '}
              {formatSize(done.reduce((sum, d) => sum + (d.status === 'deleted' ? d.size : 0), 0))} freed
            </span>
          </h2>
          <ul>
            {done.map((d) => (
              <Row key={d.id} deletion={d} disabled={busy} />
            ))}
          </ul>
        </section>
      )}
    </>
  )
}

interface RowProps {
  deletion: Deletion
  disabled: boolean
  /** Takes a queued deletion out of the queue. */
  onRemove?: () => void
}

function Row({ deletion: d, disabled, onRemove }: RowProps) {
  return (
    <li className={`queue-item ${d.status}`}>
      <StatusIcon status={d.status} />
      <div className="queue-text">
        <span className="queue-title">{d.title}</span>
        <span className="muted small">
          {d.kind === 'series' ? 'Series, from Sonarr' : formatSize(d.size)} · {describe(d)}
        </span>
        {d.error && <span className="queue-error small">{d.error}</span>}
      </div>
      {d.status === 'queued' && onRemove && (
        <button type="button" className="icon-btn small" aria-label={`Take “${d.title}” out of the queue`} disabled={disabled} onClick={onRemove}>
          <X size={15} />
        </button>
      )}
    </li>
  )
}

function describe(d: Deletion): string {
  switch (d.status) {
    case 'queued':
      return `queued ${formatWhen(d.queuedAt)}`
    case 'deleting':
      return 'deleting…'
    case 'deleted':
      return `${d.kind === 'series' ? 'removed' : 'deleted'} ${formatWhen(d.finishedAt!)}`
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
