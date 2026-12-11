import { Broom, Clock, Trash2, X } from 'lucide-react'
import { useState } from 'react'
import { ApiError, deleteItems, keep, postpone, type EmptySeries, type List, type Suggestion } from '../api'
import type { Notice } from '../notice'
import { isActive } from '../deletion'
import { formatSize, itemName, plural } from '../format'
import { DeleteDialog } from './DeleteDialog'
import { DiskSpace } from './DiskSpace'
import { EmptySeriesPanel } from './EmptySeriesPanel'
import { State } from './State'
import { SuggestionCard } from './SuggestionCard'

type Filter = 'all' | 'movie' | 'season'

interface Props {
  list: List
  /** Called with the list as an action left it. */
  onList: (list: List) => void
  onNotice: (n: Notice) => void
  onReload: () => void
  /** Opens the deletions. */
  onOpenDeletions: () => void
}

const total = (ss: Suggestion[]) => ss.reduce((sum, s) => sum + s.size, 0)

/** The suggestions, biggest first, to delete, postpone or keep, one at a time
 *  or several at once, and the queue of deletions. */
export function SuggestionsPage({ list, onList, onNotice, onReload, onOpenDeletions }: Props) {
  const [filter, setFilter] = useState<Filter>('all')
  const [selected, setSelected] = useState<Set<string>>(new Set())
  const [busy, setBusy] = useState(false)
  // The suggestions whose deletion is being confirmed, or the empty series
  // whose removal is.
  const [confirming, setConfirming] = useState<Suggestion[] | null>(null)
  const [removing, setRemoving] = useState<EmptySeries[] | null>(null)

  const shown = list.suggestions.filter((s) => filter === 'all' || s.kind === filter)
  // Those gone from the list since they were selected don't count.
  const chosen = list.suggestions.filter((s) => selected.has(s.key))

  /** Runs an action that answers with the list, telling how it went. */
  const act = async (action: () => Promise<List>, done: string) => {
    setBusy(true)
    try {
      onList(await action())
      setSelected(new Set())
      onNotice({ text: done })
    } catch (err) {
      const e = err as ApiError
      onNotice({ text: e.message, failed: true })
      if (e.status === 409) onReload()
    } finally {
      setBusy(false)
    }
  }

  const what = (names: string[], word: string) => (names.length === 1 ? `“${names[0]}”` : plural(names.length, word))

  const remove = (ss: Suggestion[]) => {
    setConfirming(null)
    const w = what(ss.map(itemName), 'item')
    void act(() => deleteItems(ss.map((s) => s.key)), ss.length === 1 ? `${w} is queued for deletion.` : `${w} are queued for deletion.`)
  }

  const removeSeries = (es: EmptySeries[]) => {
    setRemoving(null)
    const w = what(es.map((e) => e.title), 'series')
    void act(() => deleteItems(es.map((e) => e.key)), `${w} queued for removal from Sonarr.`)
  }

  const putOff = (ss: Suggestion[]) => {
    const what = ss.length === 1 ? `“${itemName(ss[0])}”` : plural(ss.length, 'item')
    void act(() => postpone(ss.map((s) => s.key)), `Postponed ${what}.`)
  }

  const keepForever = (s: Suggestion, series: boolean) =>
    void act(() => keep(s.key, series), `Kept “${series ? s.title : itemName(s)}” forever.`)

  const toggle = (key: string) =>
    setSelected((cur) => {
      const next = new Set(cur)
      if (!next.delete(key)) next.add(key)
      return next
    })

  const waiting = list.queue.filter(isActive)

  const counts: Record<Filter, Suggestion[]> = {
    all: list.suggestions,
    movie: list.suggestions.filter((s) => s.kind === 'movie'),
    season: list.suggestions.filter((s) => s.kind === 'season'),
  }

  return (
    <>
      {waiting.length > 0 && (
        <div className="notice" role="status">
          <span>
            Deleting, one item at a time: {waiting.length} to go, {formatSize(waiting.reduce((sum, d) => sum + d.size, 0))}.
          </span>
          <a
            href="/deletions"
            onClick={(ev) => {
              if (ev.button === 0 && !ev.metaKey && !ev.ctrlKey && !ev.shiftKey && !ev.altKey) {
                ev.preventDefault()
                onOpenDeletions()
              }
            }}
          >
            See the deletions
          </a>
        </div>
      )}

      <DiskSpace disks={list.disks} lowSpace={list.lowSpace} suggestions={shown} />

      {!list.scannedAt ? (
        <State icon={<Broom size={40} className="spin-slow" />} title="Scanning the library…">
          <p>The suggestions show once Plex, Radarr and Sonarr were read.</p>
        </State>
      ) : list.suggestions.length === 0 ? (
        <State icon={<Broom size={40} />} title="Nothing to suggest">
          <p>Nothing the household watched whole sits unwatched for long enough. New suggestions are told on Telegram.</p>
        </State>
      ) : (
        <>
          <div className="list-head">
            <div className="chips" role="group" aria-label="Show">
              {(
                [
                  ['all', 'All'],
                  ['movie', 'Movies'],
                  ['season', 'TV'],
                ] as [Filter, string][]
              ).map(([f, label]) => (
                <button key={f} type="button" className="chip" aria-pressed={filter === f} onClick={() => setFilter(f)}>
                  {label} <span className="muted">{counts[f].length}</span>
                </button>
              ))}
            </div>
            <span className="list-total">
              {plural(shown.length, 'suggestion')} · {formatSize(total(shown))}
            </span>
          </div>

          <div className="cards">
            {shown.map((s) => (
              <SuggestionCard
                key={s.key}
                suggestion={s}
                selected={selected.has(s.key)}
                disabled={busy}
                onSelect={() => toggle(s.key)}
                onDelete={() => setConfirming([s])}
                onPostpone={() => putOff([s])}
                onKeep={(series) => keepForever(s, series)}
              />
            ))}
          </div>
        </>
      )}

      {(filter === 'all' || filter === 'season') && (
        <EmptySeriesPanel series={list.emptySeries} disabled={busy} onRemove={setRemoving} />
      )}

      {confirming && (
        <DeleteDialog
          title={confirming.length === 1 ? `Delete “${itemName(confirming[0])}”?` : `Delete ${plural(confirming.length, 'item')}?`}
          action="Delete"
          onCancel={() => setConfirming(null)}
          onConfirm={() => remove(confirming)}
        >
          {[confirming.some((s) => s.kind === 'movie') && 'Radarr', confirming.some((s) => s.kind === 'season') && 'Sonarr']
            .filter(Boolean)
            .join(' and ')}{' '}
          delete{confirming.some((s) => s.kind === 'movie') !== confirming.some((s) => s.kind === 'season') ? 's' : ''} the
          files, {formatSize(total(confirming))}, for good, one item at a time.
        </DeleteDialog>
      )}

      {removing && (
        <DeleteDialog
          title={removing.length === 1 ? `Remove “${removing[0].title}” from Sonarr?` : `Remove ${plural(removing.length, 'series', 'series')} from Sonarr?`}
          action="Remove"
          onCancel={() => setRemoving(null)}
          onConfirm={() => removeSeries(removing)}
        >
          Sonarr removes {removing.length === 1 ? 'it, with its folder' : 'them, with their folders'}: there is nothing on
          disk. {removing.length === 1 ? 'It' : 'They'} can be added again later.
        </DeleteDialog>
      )}

      {chosen.length > 0 && (
        <div className="bulk-bar" role="region" aria-label="Selected">
          <span className="bulk-text">
            {plural(chosen.length, 'selected', 'selected')} · {formatSize(total(chosen))}
          </span>
          <button type="button" className="btn" disabled={busy} onClick={() => putOff(chosen)}>
            <Clock size={16} aria-hidden /> Postpone
          </button>
          <button type="button" className="btn danger-solid" disabled={busy} onClick={() => setConfirming(chosen)}>
            <Trash2 size={16} aria-hidden /> Delete
          </button>
          <button type="button" className="icon-btn" aria-label="Clear the selection" onClick={() => setSelected(new Set())}>
            <X size={16} />
          </button>
        </div>
      )}
    </>
  )
}
