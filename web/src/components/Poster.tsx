import { Clapperboard, Tv } from 'lucide-react'
import { useState } from 'react'

/** The poster at url, or the icon of the kind when there is none or it fails
 *  to load. */
export function Poster({ url, kind }: { url: string; kind: string }) {
  const [failed, setFailed] = useState(false)
  if (!url || failed) {
    const Icon = kind === 'movie' ? Clapperboard : Tv
    return (
      <div className="poster poster-missing" aria-hidden>
        <Icon size={26} />
      </div>
    )
  }
  return <img className="poster" src={url} alt="" loading="lazy" referrerPolicy="no-referrer" onError={() => setFailed(true)} />
}
