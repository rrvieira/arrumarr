import { Trash2 } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import type { Deletion, SeriesState, Suggestion } from '../api'
import { formatSize, itemName, plural } from '../format'
import { removable, tvdbOf } from '../series'

interface Props {
  items: Suggestion[]
  /** The states of the series of the seasons suggested. */
  series: SeriesState[]
  /** The deletions queued or under way, which count as being deleted. */
  queue: Deletion[]
  onCancel: () => void
  /** Called with the keys of the series to remove from Sonarr too. */
  onConfirm: (removeSeries: string[]) => void
}

/** Asks to confirm deleting items, telling what is freed, and offers to
 *  remove from Sonarr the series they leave empty. */
export function DeleteDialog({ items, series, queue, onCancel, onConfirm }: Props) {
  const ref = useRef<HTMLDialogElement>(null)
  const deleting = new Set([
    ...items.map((s) => s.key),
    ...queue.filter((d) => d.status === 'queued' || d.status === 'deleting').map((d) => d.key),
  ])
  const tvdbs = new Set(items.filter((s) => s.kind === 'season').map((s) => tvdbOf(s.key)))
  const emptied = series.filter((st) => tvdbs.has(tvdbOf(st.key)) && removable(st, deleting))
  // On by default: the owner unticks those to keep.
  const [kept, setKept] = useState<Set<string>>(new Set())

  useEffect(() => {
    ref.current?.showModal()
  }, [])

  const size = items.reduce((sum, s) => sum + s.size, 0)
  const kinds = [items.some((s) => s.kind === 'movie') && 'Radarr', items.some((s) => s.kind === 'season') && 'Sonarr'].filter(Boolean)

  return (
    <dialog ref={ref} className="dialog" onClose={onCancel} aria-labelledby="delete-title">
      <h2 id="delete-title">{items.length === 1 ? `Delete “${itemName(items[0])}”?` : `Delete ${plural(items.length, 'item')}?`}</h2>
      <p>
        {kinds.join(' and ')} delete{kinds.length === 1 ? 's' : ''} the files, {formatSize(size)}, for good, one item at a
        time.
      </p>
      {emptied.map((st) => (
        <div key={st.key} className="checkbox">
          <input
            id={`remove-${st.key}`}
            type="checkbox"
            checked={!kept.has(st.key)}
            onChange={(ev) =>
              setKept((cur) => {
                const next = new Set(cur)
                if (ev.target.checked) next.delete(st.key)
                else next.add(st.key)
                return next
              })
            }
          />
          <div>
            <label htmlFor={`remove-${st.key}`}>
              Also remove <b>{st.title}</b> from Sonarr
            </label>
            <p className="field-note">
              It ended, its last season is among those deleted, and nothing of it would be left on disk. It can be added again
              later.
            </p>
          </div>
        </div>
      ))}
      <div className="dialog-actions">
        {/* Focused, so that Enter never deletes by mistake. */}
        <button type="button" className="btn" autoFocus onClick={() => ref.current?.close()}>
          Cancel
        </button>
        <button
          type="button"
          className="btn danger-solid"
          onClick={() => onConfirm(emptied.filter((st) => !kept.has(st.key)).map((st) => st.key))}
        >
          <Trash2 size={16} aria-hidden /> Delete
        </button>
      </div>
    </dialog>
  )
}
