import type { SeriesState } from './api'

/** The TVDB ID of a season or series key, e.g. "season:383203:3". */
export const tvdbOf = (key: string) => key.split(':')[1]

/** Whether the series can be removed from Sonarr once the seasons in
 *  deleting are: it ended, its last season is among them (so it was watched,
 *  as only seasons watched whole are suggested), and they are all it has on
 *  disk, specials included. Mirrors library.SeriesState.Removable. */
export function removable(st: SeriesState, deleting: Set<string>): boolean {
  const season = (n: number) => `season:${tvdbOf(st.key)}:${n}`
  return (
    st.ended &&
    st.lastSeason > 0 &&
    !st.specialsOnDisk &&
    deleting.has(season(st.lastSeason)) &&
    st.seasonsOnDisk.every((n) => deleting.has(season(n)))
  )
}
