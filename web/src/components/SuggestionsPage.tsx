import { Broom, Clock, Trash2, X } from 'lucide-react'
import { useState } from 'react'
import { ApiError, deleteItems, keep, postpone, unqueue, type List, type Suggestion } from '../api'
import type { Notice } from '../notice'
import { formatSize, itemName, plural } from '../format'
import { DeleteDialog } from './DeleteDialog'
import { QueuePanel } from './QueuePanel'
import { State } from './State'
import { SuggestionCard } from './SuggestionCard'

type Filter = 'all' | 'movie' | 'season'

interface Props {
  list: List
  /** Called with the list as an action left it. */
  onList: (list: List) => void
  onNotice: (n: Notice) => void
  onReload: () => void
}

const total = (ss: Suggestion[]) => ss.reduce((sum, s) => sum + s.size, 0)

/** The suggestions, biggest first, to delete, postpone or keep, one at a time
 *  or several at once, and the queue of deletions. */
export function SuggestionsPage({ list, onList, onNotice, onReload }: Props) {
  const [filter, setFilter] = useState<Filter>('all')
  const [selected, setSelected] = useState<Set<string>>(new Set())
  const [busy, setBusy] = useState(false)
  // The suggestions whose deletion is being confirmed.
  const [confirming, setConfirming] = useState<Suggestion[] | null>(null)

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

  const remove = (ss: Suggestion[], removeSeries: string[]) => {
    setConfirming(null)
    const what = ss.length === 1 ? `“${itemName(ss[0])}”` : plural(ss.length, 'item')
    void act(
      () => deleteItems(ss.map((s) => s.key), removeSeries),
      ss.length === 1 ? `${what} is queued for deletion.` : `${what} are queued for deletion.`,
    )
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

  const counts: Record<Filter, Suggestion[]> = {
    all: list.suggestions,
    movie: list.suggestions.filter((s) => s.kind === 'movie'),
    season: list.suggestions.filter((s) => s.kind === 'season'),
  }

  return (
    <>
      <QueuePanel
        queue={list.queue}
        onRemove={(d) => void act(() => unqueue(d.id), `“${d.title}” is out of the queue.`)}
        disabled={busy}
      />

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

      {confirming && (
        <DeleteDialog
          items={confirming}
          series={list.series}
          queue={list.queue}
          onCancel={() => setConfirming(null)}
          onConfirm={(removeSeries) => remove(confirming, removeSeries)}
        />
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
