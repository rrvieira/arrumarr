package servarr

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
)

// Radarr holds the movie library.
type Radarr struct {
	c client
}

// NewRadarr returns a Radarr client that sends its requests through hc.
func NewRadarr(cfg Config, hc *http.Client) *Radarr {
	return &Radarr{c: newClient("radarr", cfg, hc)}
}

// Movie is a movie in Radarr.
type Movie struct {
	ID        int
	TMDBID    int
	Title     string
	Year      int
	Monitored bool
	HasFile   bool
	// Size is what its files take on disk.
	Size      int64
	PosterURL string
}

type movie struct {
	ID         int     `json:"id"`
	TMDBID     int     `json:"tmdbId"`
	Title      string  `json:"title"`
	Year       int     `json:"year"`
	Monitored  bool    `json:"monitored"`
	HasFile    bool    `json:"hasFile"`
	SizeOnDisk int64   `json:"sizeOnDisk"`
	Images     []image `json:"images"`
	Statistics struct {
		SizeOnDisk int64 `json:"sizeOnDisk"`
	} `json:"statistics"`
}

func (m movie) movie() Movie {
	return Movie{
		ID:        m.ID,
		TMDBID:    m.TMDBID,
		Title:     m.Title,
		Year:      m.Year,
		Monitored: m.Monitored,
		HasFile:   m.HasFile,
		// Older versions only have the first, newer ones may move it to the
		// second.
		Size:      max(m.SizeOnDisk, m.Statistics.SizeOnDisk),
		PosterURL: posterURL(m.Images),
	}
}

// Version returns the version of Radarr.
func (r *Radarr) Version(ctx context.Context) (string, error) {
	return r.c.version(ctx)
}

// Disks returns the disk of each root folder of Radarr.
func (r *Radarr) Disks(ctx context.Context) ([]Disk, error) {
	return r.c.disks(ctx)
}

// Movies returns the movies in the library.
func (r *Radarr) Movies(ctx context.Context) ([]Movie, error) {
	return r.movies(ctx, nil)
}

// MovieByTMDB returns the movie with the given TMDB ID. It reports false when
// the library has none.
func (r *Radarr) MovieByTMDB(ctx context.Context, tmdbID int) (Movie, bool, error) {
	movies, err := r.movies(ctx, url.Values{"tmdbId": {strconv.Itoa(tmdbID)}})
	if err != nil || len(movies) == 0 {
		return Movie{}, false, err
	}
	return movies[0], true, nil
}

func (r *Radarr) movies(ctx context.Context, query url.Values) ([]Movie, error) {
	var raw []movie
	if err := r.c.get(ctx, "movie", query, &raw); err != nil {
		return nil, err
	}
	movies := make([]Movie, len(raw))
	for i, m := range raw {
		movies[i] = m.movie()
	}
	return movies, nil
}

// Unmonitor unmonitors the movies with the given IDs, which keeps Radarr
// from upgrading or downloading them again. Unmonitoring a movie that is
// not monitored does nothing.
func (r *Radarr) Unmonitor(ctx context.Context, ids ...int) error {
	return r.c.do(ctx, http.MethodPut, "movie/editor", nil, map[string]any{"movieIds": ids, "monitored": false}, nil)
}

// DeleteMovie removes the movie with the given ID from the library, and
// deletes its files. It is not excluded from being added again.
func (r *Radarr) DeleteMovie(ctx context.Context, id int) error {
	q := url.Values{"deleteFiles": {"true"}, "addImportExclusion": {"false"}}
	return r.c.do(ctx, http.MethodDelete, "movie/"+strconv.Itoa(id), q, nil, nil)
}
