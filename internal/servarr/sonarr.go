package servarr

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// Sonarr holds the TV show library.
type Sonarr struct {
	c client
}

// NewSonarr returns a Sonarr client that sends its requests through hc.
func NewSonarr(cfg Config, hc *http.Client) *Sonarr {
	return &Sonarr{c: newClient("sonarr", cfg, hc)}
}

// Series is a TV show in Sonarr.
type Series struct {
	ID     int
	TVDBID int
	Title  string
	Year   int
	// Ended is true when no more seasons are expected.
	Ended bool
	// Path is its folder, which holds the folders of its seasons.
	Path      string
	PosterURL string
	Seasons   []SeasonStats
}

// SeasonStats is what a series tells about one of its seasons.
type SeasonStats struct {
	Number int
	// Files counts its episode files, and Size what they take on disk.
	Files int
	Size  int64
}

type series struct {
	ID      int     `json:"id"`
	TVDBID  int     `json:"tvdbId"`
	Title   string  `json:"title"`
	Year    int     `json:"year"`
	Status  string  `json:"status"`
	Ended   bool    `json:"ended"`
	Path    string  `json:"path"`
	Images  []image `json:"images"`
	Seasons []struct {
		SeasonNumber int `json:"seasonNumber"`
		Statistics   struct {
			EpisodeFileCount int   `json:"episodeFileCount"`
			SizeOnDisk       int64 `json:"sizeOnDisk"`
		} `json:"statistics"`
	} `json:"seasons"`
}

// Episode is an episode in Sonarr.
type Episode struct {
	ID     int
	Season int
	Number int
	// AiredAt is zero when Sonarr doesn't know when it airs.
	AiredAt time.Time
	// FileID is 0 when it has no file.
	FileID    int
	Monitored bool
}

// EpisodeFile is a file of one or more episodes.
type EpisodeFile struct {
	ID     int
	Season int
	Path   string
	Size   int64
}

// Version returns the version of Sonarr.
func (s *Sonarr) Version(ctx context.Context) (string, error) {
	return s.c.version(ctx)
}

// Disks returns the disk of each root folder of Sonarr.
func (s *Sonarr) Disks(ctx context.Context) ([]Disk, error) {
	return s.c.disks(ctx)
}

// Series returns the TV shows in the library.
func (s *Sonarr) Series(ctx context.Context) ([]Series, error) {
	var raw []series
	if err := s.c.get(ctx, "series", nil, &raw); err != nil {
		return nil, err
	}
	shows := make([]Series, len(raw))
	for i, sr := range raw {
		shows[i] = Series{
			ID:        sr.ID,
			TVDBID:    sr.TVDBID,
			Title:     sr.Title,
			Year:      sr.Year,
			Ended:     sr.Ended || sr.Status == "ended",
			Path:      sr.Path,
			PosterURL: posterURL(sr.Images),
		}
		for _, season := range sr.Seasons {
			shows[i].Seasons = append(shows[i].Seasons, SeasonStats{
				Number: season.SeasonNumber,
				Files:  season.Statistics.EpisodeFileCount,
				Size:   season.Statistics.SizeOnDisk,
			})
		}
	}
	return shows, nil
}

// Episodes returns the episodes of the series with the given ID.
func (s *Sonarr) Episodes(ctx context.Context, seriesID int) ([]Episode, error) {
	var raw []struct {
		ID            int        `json:"id"`
		SeasonNumber  int        `json:"seasonNumber"`
		EpisodeNumber int        `json:"episodeNumber"`
		AirDateUTC    *time.Time `json:"airDateUtc"`
		EpisodeFileID int        `json:"episodeFileId"`
		HasFile       bool       `json:"hasFile"`
		Monitored     bool       `json:"monitored"`
	}
	if err := s.c.get(ctx, "episode", url.Values{"seriesId": {strconv.Itoa(seriesID)}}, &raw); err != nil {
		return nil, err
	}
	episodes := make([]Episode, len(raw))
	for i, e := range raw {
		episodes[i] = Episode{ID: e.ID, Season: e.SeasonNumber, Number: e.EpisodeNumber, Monitored: e.Monitored}
		if e.AirDateUTC != nil {
			episodes[i].AiredAt = *e.AirDateUTC
		}
		if e.HasFile {
			episodes[i].FileID = e.EpisodeFileID
		}
	}
	return episodes, nil
}

// EpisodeFiles returns the episode files of the series with the given ID.
func (s *Sonarr) EpisodeFiles(ctx context.Context, seriesID int) ([]EpisodeFile, error) {
	var raw []struct {
		ID           int    `json:"id"`
		SeasonNumber int    `json:"seasonNumber"`
		Path         string `json:"path"`
		Size         int64  `json:"size"`
	}
	if err := s.c.get(ctx, "episodefile", url.Values{"seriesId": {strconv.Itoa(seriesID)}}, &raw); err != nil {
		return nil, err
	}
	files := make([]EpisodeFile, len(raw))
	for i, f := range raw {
		files[i] = EpisodeFile{ID: f.ID, Season: f.SeasonNumber, Path: f.Path, Size: f.Size}
	}
	return files, nil
}

// Unmonitor unmonitors the episodes with the given IDs, which keeps Sonarr
// from upgrading or downloading them again. Their season and series are
// left as they are, so the episodes added later are monitored as before.
// Unmonitoring an episode that is not monitored does nothing.
func (s *Sonarr) Unmonitor(ctx context.Context, episodeIDs ...int) error {
	return s.c.do(ctx, http.MethodPut, "episode/monitor", nil, map[string]any{"episodeIds": episodeIDs, "monitored": false}, nil)
}

// DeleteEpisodeFile deletes the episode file with the given ID from disk.
func (s *Sonarr) DeleteEpisodeFile(ctx context.Context, id int) error {
	return s.c.do(ctx, http.MethodDelete, "episodefile/"+strconv.Itoa(id), nil, nil, nil)
}

// DeleteSeries removes the series with the given ID from the library, and
// deletes its folder with what is left in it. It is not excluded from being
// added again.
func (s *Sonarr) DeleteSeries(ctx context.Context, id int) error {
	q := url.Values{"deleteFiles": {"true"}, "addImportListExclusion": {"false"}}
	return s.c.do(ctx, http.MethodDelete, "series/"+strconv.Itoa(id), q, nil, nil)
}
