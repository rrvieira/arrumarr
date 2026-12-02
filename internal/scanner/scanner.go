// Package scanner reads the library as it stands: the movies in Radarr, the
// series in Sonarr with their episodes, and what the household played of
// them, from Plex's history. Plays are matched to movies by TMDB ID, and to
// episodes by file, since Plex and Sonarr don't always agree on the titles
// or numbers of episodes, but see the same files.
package scanner

import (
	"cmp"
	"context"
	"path"
	"slices"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/rrvieira/arrumarr/internal/library"
	"github.com/rrvieira/arrumarr/internal/plex"
	"github.com/rrvieira/arrumarr/internal/servarr"
)

// concurrency bounds the requests sent to Sonarr at once.
const concurrency = 4

// Plex is the media server, which tells what was played.
type Plex interface {
	History(ctx context.Context, since time.Time) ([]plex.Play, error)
	Library(ctx context.Context) ([]plex.Item, error)
}

// Radarr holds the movies.
type Radarr interface {
	Movies(ctx context.Context) ([]servarr.Movie, error)
}

// Sonarr holds the series.
type Sonarr interface {
	Series(ctx context.Context) ([]servarr.Series, error)
	Episodes(ctx context.Context, seriesID int) ([]servarr.Episode, error)
	EpisodeFiles(ctx context.Context, seriesID int) ([]servarr.EpisodeFile, error)
}

// Members tells who lives in the house.
type Members interface {
	Members(ctx context.Context) ([]library.Member, error)
}

// Sources are what a scan reads.
type Sources struct {
	Plex    Plex
	Radarr  Radarr
	Sonarr  Sonarr
	Members Members
}

// show is a series with its episodes and their files.
type show struct {
	series   servarr.Series
	episodes []servarr.Episode
	files    []servarr.EpisodeFile
}

// Scan reads the library, as of now, from src.
func Scan(ctx context.Context, src Sources, now time.Time) (*library.Snapshot, error) {
	var (
		members []library.Member
		plays   []plex.Play
		items   []plex.Item
		movies  []servarr.Movie
		shows   []show
		empty   []library.EmptySeries
	)
	g, gctx := errgroup.WithContext(ctx)
	g.Go(func() (err error) {
		members, err = src.Members.Members(gctx)
		return err
	})
	g.Go(func() (err error) {
		plays, err = src.Plex.History(gctx, time.Time{})
		return err
	})
	g.Go(func() (err error) {
		items, err = src.Plex.Library(gctx)
		return err
	})
	g.Go(func() (err error) {
		movies, err = src.Radarr.Movies(gctx)
		return err
	})
	g.Go(func() (err error) {
		shows, empty, err = readShows(gctx, src.Sonarr)
		return err
	})
	if err := g.Wait(); err != nil {
		return nil, err
	}
	snap := build(now, members, plays, items, movies, shows)
	snap.Empty = empty
	return snap, nil
}

// readShows reads the series that have files, with their episodes and files:
// the others have nothing to suggest. Of the others, those that ended are
// empty unless an episode is monitored.
func readShows(ctx context.Context, sonarr Sonarr) ([]show, []library.EmptySeries, error) {
	all, err := sonarr.Series(ctx)
	if err != nil {
		return nil, nil, err
	}
	var withFiles, ended []servarr.Series
	for _, sr := range all {
		switch {
		case slices.ContainsFunc(sr.Seasons, func(s servarr.SeasonStats) bool { return s.Files > 0 }):
			withFiles = append(withFiles, sr)
		case sr.Ended:
			ended = append(ended, sr)
		}
	}
	shows := make([]show, len(withFiles))
	monitored := make([]bool, len(ended))
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(concurrency)
	for i, sr := range withFiles {
		g.Go(func() (err error) {
			shows[i].series = sr
			if shows[i].episodes, err = sonarr.Episodes(gctx, sr.ID); err != nil {
				return err
			}
			shows[i].files, err = sonarr.EpisodeFiles(gctx, sr.ID)
			return err
		})
	}
	for i, sr := range ended {
		g.Go(func() error {
			episodes, err := sonarr.Episodes(gctx, sr.ID)
			monitored[i] = slices.ContainsFunc(episodes, func(e servarr.Episode) bool { return e.Monitored })
			return err
		})
	}
	if err := g.Wait(); err != nil {
		return nil, nil, err
	}
	var empty []library.EmptySeries
	for i, sr := range ended {
		if monitored[i] {
			continue
		}
		e := library.EmptySeries{SonarrID: sr.ID, TVDBID: sr.TVDBID, Title: sr.Title, Year: sr.Year, PosterURL: sr.PosterURL}
		for _, season := range sr.Seasons {
			if season.Number > 0 {
				e.Seasons++
			}
		}
		empty = append(empty, e)
	}
	return shows, empty, nil
}

// episodeRef locates an episode in a snapshot.
type episodeRef struct {
	series, season, episode int
}

func build(now time.Time, members []library.Member, plays []plex.Play, items []plex.Item, movies []servarr.Movie, shows []show) *library.Snapshot {
	snap := &library.Snapshot{At: now, Members: members, RatingKeys: map[string]library.Key{}}

	movieByTMDB := map[int]int{}
	for _, m := range movies {
		movieByTMDB[m.TMDBID] = len(snap.Movies)
		snap.Movies = append(snap.Movies, library.MovieInfo{
			RadarrID:  m.ID,
			TMDBID:    m.TMDBID,
			Title:     m.Title,
			Year:      m.Year,
			PosterURL: m.PosterURL,
			HasFile:   m.HasFile,
			Size:      m.Size,
		})
	}

	// The episodes of each file, by the file's path.
	episodesByFile := map[string][]episodeRef{}
	for si, sh := range shows {
		info := library.SeriesInfo{
			SonarrID:  sh.series.ID,
			TVDBID:    sh.series.TVDBID,
			Title:     sh.series.Title,
			Year:      sh.series.Year,
			PosterURL: sh.series.PosterURL,
			Ended:     sh.series.Ended,
		}
		for _, stats := range sh.series.Seasons {
			if stats.Number > 0 {
				info.Seasons = append(info.Seasons, library.SeasonInfo{Number: stats.Number, Size: stats.Size})
			}
		}
		slices.SortFunc(info.Seasons, func(a, b library.SeasonInfo) int { return cmp.Compare(a.Number, b.Number) })

		filePaths := map[int]string{}
		for _, f := range sh.files {
			filePaths[f.ID] = path.Clean(f.Path)
		}
		episodes := slices.Clone(sh.episodes)
		slices.SortFunc(episodes, func(a, b servarr.Episode) int { return cmp.Compare(a.Number, b.Number) })
		for _, e := range episodes {
			season := slices.IndexFunc(info.Seasons, func(s library.SeasonInfo) bool { return s.Number == e.Season })
			if season < 0 {
				// The specials, or a season the series doesn't list.
				continue
			}
			ref := episodeRef{series: si, season: season, episode: len(info.Seasons[season].Episodes)}
			info.Seasons[season].Episodes = append(info.Seasons[season].Episodes, library.Episode{
				SonarrID: e.ID,
				Number:   e.Number,
				AiredAt:  e.AiredAt,
				FileID:   e.FileID,
			})
			if p, ok := filePaths[e.FileID]; ok && e.FileID != 0 {
				episodesByFile[p] = append(episodesByFile[p], ref)
			}
		}
		snap.Series = append(snap.Series, info)
	}

	// What each Plex item is, among the library's movies and episodes.
	type match struct {
		movie    int
		episodes []episodeRef
	}
	byRatingKey := map[string]match{}
	for _, it := range items {
		m := match{movie: -1}
		switch it.Type {
		case "movie":
			i, ok := movieByTMDB[it.TMDBID]
			if !ok || it.TMDBID == 0 {
				continue
			}
			m.movie = i
			snap.RatingKeys[it.RatingKey] = library.MovieKey(it.TMDBID)
		case "episode":
			for _, f := range it.Files {
				for _, ref := range episodesByFile[path.Clean(f)] {
					if !slices.Contains(m.episodes, ref) {
						m.episodes = append(m.episodes, ref)
					}
				}
			}
			if len(m.episodes) == 0 {
				continue
			}
			ref := m.episodes[0]
			sr := snap.Series[ref.series]
			snap.RatingKeys[it.RatingKey] = library.SeasonKey(sr.TVDBID, sr.Seasons[ref.season].Number)
		default:
			continue
		}
		byRatingKey[it.RatingKey] = m
	}

	household := map[int64]bool{}
	for _, m := range members {
		household[m.AccountID] = true
	}
	for _, p := range plays {
		m, ok := byRatingKey[p.RatingKey]
		if !ok || p.RatingKey == "" || !household[p.AccountID] {
			continue
		}
		play := library.Play{AccountID: p.AccountID, At: p.At}
		if m.movie >= 0 {
			movie := &snap.Movies[m.movie]
			movie.Plays = append(movie.Plays, play)
		}
		for _, ref := range m.episodes {
			e := &snap.Series[ref.series].Seasons[ref.season].Episodes[ref.episode]
			e.Plays = append(e.Plays, play)
		}
	}
	return snap
}
