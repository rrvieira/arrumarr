// Package library holds what Arrumarr reasons about: the movies and seasons
// in Radarr and Sonarr, what the household played of them, and the owner's
// decisions; and the rules that tell which of them to suggest deleting. It
// does no I/O.
package library

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Kind is what a Key identifies.
type Kind string

const (
	Movie  Kind = "movie"
	Season Kind = "season"
	// Series is only kept whole: its seasons are the items.
	Series Kind = "series"
)

// Key identifies a movie, a season or a series by its TMDB or TVDB ID, which
// outlive Radarr's and Sonarr's own IDs when a title is deleted and added
// again. Keys are stored: their form must not change.
type Key string

// MovieKey returns the key of the movie with the given TMDB ID.
func MovieKey(tmdbID int) Key {
	return Key("movie:" + strconv.Itoa(tmdbID))
}

// SeasonKey returns the key of a season of the series with the given TVDB
// ID.
func SeasonKey(tvdbID, season int) Key {
	return Key(fmt.Sprintf("season:%d:%d", tvdbID, season))
}

// SeriesKey returns the key of the series with the given TVDB ID.
func SeriesKey(tvdbID int) Key {
	return Key("series:" + strconv.Itoa(tvdbID))
}

// Kind returns what k identifies, or "" when k is not a key.
func (k Key) Kind() Kind {
	parts := strings.Split(string(k), ":")
	for _, p := range parts[1:] {
		if n, err := strconv.Atoi(p); err != nil || n < 0 || strconv.Itoa(n) != p {
			return ""
		}
	}
	switch {
	case parts[0] == string(Movie) && len(parts) == 2,
		parts[0] == string(Series) && len(parts) == 2,
		parts[0] == string(Season) && len(parts) == 3:
		return Kind(parts[0])
	}
	return ""
}

// SeriesKey returns the key of the series of a season key, or "" for any
// other key.
func (k Key) SeriesKey() Key {
	if k.Kind() != Season {
		return ""
	}
	parts := strings.Split(string(k), ":")
	return Key(string(Series) + ":" + parts[1])
}

// Member is someone of the household: a user of the Plex Home of the
// server's owner. Their plays are the only ones that count.
type Member struct {
	// AccountID is the member's account in the server's history: 1 for the
	// owner, their plex.tv ID for the others.
	AccountID int64  `json:"accountId"`
	Name      string `json:"name"`
}

// Play is a play of a member that went past Plex's watched threshold.
type Play struct {
	AccountID int64
	At        time.Time
}

// MovieInfo is a movie in Radarr, with the plays of the household.
type MovieInfo struct {
	RadarrID  int
	TMDBID    int
	Title     string
	Year      int
	PosterURL string
	HasFile   bool
	// Size is what its files take on disk.
	Size  int64
	Plays []Play
}

// SeriesInfo is a series in Sonarr, with the plays of the household.
type SeriesInfo struct {
	SonarrID  int
	TVDBID    int
	Title     string
	Year      int
	PosterURL string
	// Ended is true when no more seasons are expected.
	Ended bool
	// SpecialFiles counts the files of its specials, which are no item.
	SpecialFiles int
	// Seasons are those Sonarr knows, but the specials, by number.
	Seasons []SeasonInfo
}

// SeasonInfo is a season of a series.
type SeasonInfo struct {
	Number int
	// Size is what its files take on disk.
	Size     int64
	Episodes []Episode
}

// Episode is an episode of a season, as Sonarr knows it.
type Episode struct {
	SonarrID int
	Number   int
	// AiredAt is zero when Sonarr doesn't know when it airs.
	AiredAt time.Time
	// FileID is the ID of its file in Sonarr, 0 when it has none.
	FileID int
	Plays  []Play
}

// Snapshot is the library as a scan read it.
type Snapshot struct {
	// At is when the scan started: what happened since may be missing.
	At      time.Time
	Members []Member
	Movies  []MovieInfo
	Series  []SeriesInfo
	// RatingKeys maps the Plex rating keys of the movies and episodes to the
	// key of their item, which tells what is being played.
	RatingKeys map[string]Key
}

// Item is a movie, or a season of a series: what can be suggested for
// deletion.
type Item struct {
	Key  Key
	Kind Kind
	// Title is the movie's or the series' title.
	Title string
	Year  int
	// Season is the season's number, 0 for a movie.
	Season    int
	PosterURL string
	// Size is what its files take on disk.
	Size     int64
	HasFiles bool
	// Finished is always true for a movie. A season is finished when all of
	// its episodes aired, and the series ended or has a later season.
	Finished bool
	// Episodes is how many episodes the season has, 1 for a movie: a member
	// watched the item once they played that many of them.
	Episodes int
	// Viewings tell what each member played of it, in the order of the
	// snapshot's members.
	Viewings []Viewing

	// RadarrID is the movie's ID in Radarr.
	RadarrID int
	// SonarrID is the ID of the season's series in Sonarr, and EpisodeIDs
	// and FileIDs those of its episodes and of their files.
	SonarrID   int
	EpisodeIDs []int
	FileIDs    []int
}

// Viewing is what a member played of an item.
type Viewing struct {
	Member Member
	// Played is how many of the item's episodes the member played: 1 or 0
	// for a movie.
	Played int
	// Last is when they last played any of it, zero if never.
	Last time.Time
}

// Name names the item for people: "Dune (2021)", or "Ted Lasso · Season 3".
func (it Item) Name() string {
	if it.Kind == Season {
		return fmt.Sprintf("%s · Season %d", it.Title, it.Season)
	}
	if it.Year > 0 {
		return fmt.Sprintf("%s (%d)", it.Title, it.Year)
	}
	return it.Title
}

// SeriesKey returns the key of a season's series, or "" for a movie.
func (it Item) SeriesKey() Key {
	return it.Key.SeriesKey()
}

// Watched tells whether v covers the whole item.
func (it Item) Watched(v Viewing) bool {
	return it.Episodes > 0 && v.Played >= it.Episodes
}

// LastPlayed returns when a member last played any of the item, zero if
// never.
func (it Item) LastPlayed() time.Time {
	var last time.Time
	for _, v := range it.Viewings {
		if v.Last.After(last) {
			last = v.Last
		}
	}
	return last
}

// Items returns the movies and seasons of s, as of now.
func (s *Snapshot) Items(now time.Time) []Item {
	var items []Item
	for _, m := range s.Movies {
		items = append(items, s.movieItem(m))
	}
	for _, sr := range s.Series {
		for i := range sr.Seasons {
			items = append(items, s.seasonItem(sr, i, now))
		}
	}
	return items
}

// Item returns the item with the given key, as of now. It reports false when
// s has none.
func (s *Snapshot) Item(k Key, now time.Time) (Item, bool) {
	for _, m := range s.Movies {
		if MovieKey(m.TMDBID) == k {
			return s.movieItem(m), true
		}
	}
	for _, sr := range s.Series {
		for i, season := range sr.Seasons {
			if SeasonKey(sr.TVDBID, season.Number) == k {
				return s.seasonItem(sr, i, now), true
			}
		}
	}
	return Item{}, false
}

// Without returns a copy of s in which the item with the given key has no
// files, as once deleted, or without the series with the given key. s is
// left as it is.
func (s *Snapshot) Without(k Key) *Snapshot {
	c := *s
	c.Movies = slices.DeleteFunc(slices.Clone(s.Movies), func(m MovieInfo) bool { return MovieKey(m.TMDBID) == k })
	c.Series = slices.DeleteFunc(slices.Clone(s.Series), func(sr SeriesInfo) bool { return SeriesKey(sr.TVDBID) == k })
	for i, sr := range c.Series {
		for j, season := range sr.Seasons {
			if SeasonKey(sr.TVDBID, season.Number) != k {
				continue
			}
			sr.Seasons = slices.Clone(sr.Seasons)
			season.Size = 0
			season.Episodes = slices.Clone(season.Episodes)
			for e := range season.Episodes {
				season.Episodes[e].FileID = 0
			}
			sr.Seasons[j] = season
			c.Series[i] = sr
		}
	}
	return &c
}

func (s *Snapshot) movieItem(m MovieInfo) Item {
	it := Item{
		Key:       MovieKey(m.TMDBID),
		Kind:      Movie,
		Title:     m.Title,
		Year:      m.Year,
		PosterURL: m.PosterURL,
		Size:      m.Size,
		HasFiles:  m.HasFile,
		Finished:  true,
		Episodes:  1,
		RadarrID:  m.RadarrID,
	}
	for _, member := range s.Members {
		v := Viewing{Member: member}
		for _, p := range m.Plays {
			if p.AccountID == member.AccountID {
				v.Played = 1
				v.Last = later(v.Last, p.At)
			}
		}
		it.Viewings = append(it.Viewings, v)
	}
	return it
}

func (s *Snapshot) seasonItem(sr SeriesInfo, i int, now time.Time) Item {
	season := sr.Seasons[i]
	it := Item{
		Key:       SeasonKey(sr.TVDBID, season.Number),
		Kind:      Season,
		Title:     sr.Title,
		Year:      sr.Year,
		Season:    season.Number,
		PosterURL: sr.PosterURL,
		Size:      season.Size,
		Finished:  finished(sr, i, now),
		Episodes:  len(season.Episodes),
		SonarrID:  sr.SonarrID,
	}
	for _, e := range season.Episodes {
		it.EpisodeIDs = append(it.EpisodeIDs, e.SonarrID)
		if e.FileID != 0 && !slices.Contains(it.FileIDs, e.FileID) {
			it.FileIDs = append(it.FileIDs, e.FileID)
		}
	}
	it.HasFiles = len(it.FileIDs) > 0
	for _, member := range s.Members {
		v := Viewing{Member: member}
		for _, e := range season.Episodes {
			played := false
			for _, p := range e.Plays {
				if p.AccountID == member.AccountID {
					played = true
					v.Last = later(v.Last, p.At)
				}
			}
			if played {
				v.Played++
			}
		}
		it.Viewings = append(it.Viewings, v)
	}
	return it
}

// finished tells whether season i of sr is over: all of its episodes aired,
// and sr ended or has a later season. The last season of a series still
// running never is, even once all the episodes aired so far were watched.
func finished(sr SeriesInfo, i int, now time.Time) bool {
	season := sr.Seasons[i]
	if len(season.Episodes) == 0 {
		return false
	}
	for _, e := range season.Episodes {
		if e.AiredAt.IsZero() || e.AiredAt.After(now) {
			return false
		}
	}
	if sr.Ended {
		return true
	}
	for _, other := range sr.Seasons {
		if other.Number > season.Number {
			return true
		}
	}
	return false
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// SeriesState tells what is left of a series on disk, which tells whether
// deleting some of its seasons leaves nothing.
type SeriesState struct {
	Key    Key
	TVDBID int
	Title  string
	Ended  bool
	// LastSeason is the number of its last season with episodes, 0 if none
	// has any.
	LastSeason int
	// SeasonsOnDisk are the numbers of the seasons with files.
	SeasonsOnDisk  []int
	SpecialsOnDisk bool
}

// SeriesState returns the state of the series with the given TVDB ID. It
// reports false when s has no such series.
func (s *Snapshot) SeriesState(tvdbID int) (SeriesState, bool) {
	i := slices.IndexFunc(s.Series, func(sr SeriesInfo) bool { return sr.TVDBID == tvdbID })
	if i < 0 {
		return SeriesState{}, false
	}
	sr := s.Series[i]
	st := SeriesState{
		Key:            SeriesKey(sr.TVDBID),
		TVDBID:         sr.TVDBID,
		Title:          sr.Title,
		Ended:          sr.Ended,
		SpecialsOnDisk: sr.SpecialFiles > 0,
		SeasonsOnDisk:  []int{},
	}
	for _, season := range sr.Seasons {
		if len(season.Episodes) > 0 {
			st.LastSeason = max(st.LastSeason, season.Number)
		}
		if slices.ContainsFunc(season.Episodes, func(e Episode) bool { return e.FileID != 0 }) {
			st.SeasonsOnDisk = append(st.SeasonsOnDisk, season.Number)
		}
	}
	return st, true
}

// Removable tells whether the series can be removed from Sonarr once the
// seasons that deleting tells are deleted: it ended, its last season is
// among them, and they are all it has on disk, specials included. The last
// season being deleted tells it was watched, since only seasons watched
// whole are suggested. web/src/series.ts mirrors it.
func (st SeriesState) Removable(deleting func(Key) bool) bool {
	if !st.Ended || st.LastSeason == 0 || st.SpecialsOnDisk || !deleting(SeasonKey(st.TVDBID, st.LastSeason)) {
		return false
	}
	for _, n := range st.SeasonsOnDisk {
		if !deleting(SeasonKey(st.TVDBID, n)) {
			return false
		}
	}
	return true
}

// TVDBID returns the TVDB ID of a season or series key, or 0 for another
// key.
func (k Key) TVDBID() int {
	if kind := k.Kind(); kind != Season && kind != Series {
		return 0
	}
	n, _ := strconv.Atoi(strings.Split(string(k), ":")[1])
	return n
}
