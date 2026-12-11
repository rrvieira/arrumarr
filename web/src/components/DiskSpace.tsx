import { HardDrive, TriangleAlert } from 'lucide-react'
import type { Disk, Suggestion } from '../api'
import { formatSize } from '../format'

interface Props {
  disks: Disk[]
  /** Bytes below which a disk is low: 0 for never. */
  lowSpace: number
  /** Those shown: what deleting them all frees is told. */
  suggestions: Suggestion[]
}

/** "Movies and TV", "Movies" or "TV", as the Go code names disks. */
function diskName(d: Disk): string {
  if (d.movies && d.tv) return 'Movies and TV'
  return d.movies ? 'Movies' : 'TV'
}

/** The free space of each disk of the library, and what it would be once
 *  the suggestions shown are deleted. */
export function DiskSpace({ disks, lowSpace, suggestions }: Props) {
  if (disks.length === 0) return null
  return (
    <section className="disks" aria-label="Free space">
      {disks.map((d, i) => {
        const freed = suggestions
          .filter((s) => (s.kind === 'movie' ? d.movies : d.tv))
          .reduce((sum, s) => sum + s.size, 0)
        const pct = (n: number) => `${d.total > 0 ? Math.min(100, Math.max(0, (n / d.total) * 100)) : 0}%`
        return (
          <div key={i} className={`disk${d.low ? ' low' : ''}`}>
            <div className="disk-text">
              {d.low ? <TriangleAlert size={16} aria-hidden /> : <HardDrive size={16} aria-hidden />}
              <span>
                {disks.length > 1 && <span className="disk-name">{diskName(d)}: </span>}
                <strong>{formatSize(d.free)} free</strong> of {formatSize(d.total)}
                {d.low && <span className="disk-low"> · below {formatSize(lowSpace)}</span>}
              </span>
              {freed > 0 && (
                <span className="disk-after muted">deleting all leaves {formatSize(d.free + freed)} free</span>
              )}
            </div>
            <div className="disk-bar" aria-hidden>
              <span className="disk-used" style={{ width: pct(d.total - d.free - freed) }} />
              <span className="disk-freed" style={{ width: pct(freed) }} />
            </div>
          </div>
        )
      })}
    </section>
  )
}
