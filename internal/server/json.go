package server

import (
	"time"

	"github.com/rrvieira/arrumarr/internal/cleaner"
	"github.com/rrvieira/arrumarr/internal/library"
	"github.com/rrvieira/arrumarr/internal/settings"
)

// The JSON forms of what the API returns. web/src/api.ts mirrors them.

type statusJSON struct {
	// Configured is false until the settings are complete.
	Configured bool `json:"configured"`
	// Notifications tells whether suggestions are told on Telegram.
	Notifications bool `json:"notifications"`
	// Members names the household, as obtained last.
	Members []string    `json:"members"`
	Scan    scanJSON    `json:"scan"`
	Watcher watcherJSON `json:"watcher"`
}

type scanJSON struct {
	Scanning bool `json:"scanning"`
	// ScannedAt is when the scan that the suggestions come from started.
	ScannedAt *time.Time `json:"scannedAt,omitempty"`
	Next      *time.Time `json:"next,omitempty"`
	// Error tells why the last scan failed, if it did.
	Error string `json:"error,omitempty"`
}

type watcherJSON struct {
	// HandledUntil is when the latest play handled was made.
	HandledUntil *time.Time `json:"handledUntil,omitempty"`
	// CheckedAt is when the history was last read through, and Next when
	// it is read next.
	CheckedAt *time.Time `json:"checkedAt,omitempty"`
	Next      *time.Time `json:"next,omitempty"`
	// FailingSince is when unmonitoring started failing, and Error why it
	// last did.
	FailingSince *time.Time `json:"failingSince,omitempty"`
	Error        string     `json:"error,omitempty"`
}

type listJSON struct {
	// ScannedAt is when the scan that found the suggestions started, null
	// before the first.
	ScannedAt   *time.Time       `json:"scannedAt"`
	Suggestions []suggestionJSON `json:"suggestions"`
	Queue       []deletionJSON   `json:"queue"`
	// EmptySeries are the series Sonarr has nothing left to do with: ended,
	// with no file, and no episode monitored.
	EmptySeries []emptySeriesJSON `json:"emptySeries"`
	// Disks are those of the library, as last read: none before.
	Disks []diskJSON `json:"disks"`
	// LowSpace is the free space below which a disk is low, 0 for never.
	LowSpace int64 `json:"lowSpace"`
}

type diskJSON struct {
	Free  int64 `json:"free"`
	Total int64 `json:"total"`
	// Movies and TV tell what it holds.
	Movies bool `json:"movies"`
	TV     bool `json:"tv"`
	// Low tells whether it has less free space than LowSpace.
	Low bool `json:"low"`
}

type emptySeriesJSON struct {
	Key       library.Key `json:"key"`
	Title     string      `json:"title"`
	Year      int         `json:"year"`
	PosterURL string      `json:"posterUrl"`
	// Seasons counts its seasons, but the specials.
	Seasons int `json:"seasons"`
}

type suggestionJSON struct {
	Key   library.Key  `json:"key"`
	Kind  library.Kind `json:"kind"`
	Title string       `json:"title"`
	Year  int          `json:"year"`
	// Season is the season's number, 0 for a movie.
	Season    int    `json:"season"`
	PosterURL string `json:"posterUrl"`
	Size      int64  `json:"size"`
	// Episodes is how many episodes the season has, 1 for a movie.
	Episodes   int       `json:"episodes"`
	LastPlayed time.Time `json:"lastPlayed"`
	// Viewings tell what each member played of it.
	Viewings []viewingJSON `json:"viewings"`
	// PostponedAt is when it was last postponed, if ever.
	PostponedAt *time.Time `json:"postponedAt,omitempty"`
	// Failure tells why deleting it last failed, if it did.
	Failure *failureJSON `json:"failure,omitempty"`
}

type viewingJSON struct {
	Name string `json:"name"`
	// Played is how many of the episodes they played, 1 or 0 for a movie,
	// and Watched whether that is all.
	Played     int        `json:"played"`
	Watched    bool       `json:"watched"`
	LastPlayed *time.Time `json:"lastPlayed,omitempty"`
}

type failureJSON struct {
	At    time.Time `json:"at"`
	Error string    `json:"error"`
}

type deletionJSON struct {
	ID    int64        `json:"id"`
	Key   library.Key  `json:"key"`
	Kind  library.Kind `json:"kind"`
	Title string       `json:"title"`
	Size  int64        `json:"size"`
	// Status is a library.DeletionStatus, and Error why it was skipped or
	// failed.
	Status     string     `json:"status"`
	Error      string     `json:"error,omitempty"`
	QueuedAt   time.Time  `json:"queuedAt"`
	StartedAt  *time.Time `json:"startedAt,omitempty"`
	FinishedAt *time.Time `json:"finishedAt,omitempty"`
}

func toListJSON(l cleaner.List) listJSON {
	resp := listJSON{
		ScannedAt:   timePtr(l.ScannedAt),
		Suggestions: make([]suggestionJSON, len(l.Suggestions)),
		Queue:       make([]deletionJSON, len(l.Queue)),
		EmptySeries: make([]emptySeriesJSON, len(l.Empty)),
		Disks:       make([]diskJSON, len(l.Disks)),
		LowSpace:    l.LowSpace,
	}
	for i, d := range l.Disks {
		resp.Disks[i] = diskJSON{Free: d.Free, Total: d.Total, Movies: d.Movies, TV: d.TV, Low: d.Low(l.LowSpace)}
	}
	for i, e := range l.Empty {
		resp.EmptySeries[i] = emptySeriesJSON{Key: e.Key(), Title: e.Title, Year: e.Year, PosterURL: e.PosterURL, Seasons: e.Seasons}
	}
	for i, s := range l.Suggestions {
		sj := suggestionJSON{
			Key:         s.Key,
			Kind:        s.Kind,
			Title:       s.Title,
			Year:        s.Year,
			Season:      s.Season,
			PosterURL:   s.PosterURL,
			Size:        s.Size,
			Episodes:    s.Episodes,
			LastPlayed:  s.LastPlayed,
			Viewings:    make([]viewingJSON, len(s.Viewings)),
			PostponedAt: timePtr(s.PostponedAt),
		}
		for j, v := range s.Viewings {
			sj.Viewings[j] = viewingJSON{Name: v.Member.Name, Played: v.Played, Watched: s.Watched(v), LastPlayed: timePtr(v.Last)}
		}
		if f := s.Failure; f != nil {
			sj.Failure = &failureJSON{At: f.FinishedAt, Error: f.Error}
		}
		resp.Suggestions[i] = sj
	}
	for i, d := range l.Queue {
		resp.Queue[i] = deletionJSON{
			ID:         d.ID,
			Key:        d.Key,
			Kind:       d.Kind,
			Title:      d.Title,
			Size:       d.Size,
			Status:     string(d.Status),
			Error:      d.Error,
			QueuedAt:   d.QueuedAt,
			StartedAt:  timePtr(d.StartedAt),
			FinishedAt: timePtr(d.FinishedAt),
		}
	}
	return resp
}

type decisionsJSON struct {
	Kept      []decisionJSON `json:"kept"`
	Postponed []decisionJSON `json:"postponed"`
}

type decisionJSON struct {
	Key   library.Key  `json:"key"`
	Kind  library.Kind `json:"kind"`
	Title string       `json:"title"`
	At    time.Time    `json:"at"`
	// Until is when a postponed item may come back.
	Until *time.Time `json:"until,omitempty"`
}

func toDecisionsJSON(ds cleaner.Decisions) decisionsJSON {
	resp := decisionsJSON{Kept: make([]decisionJSON, len(ds.Kept)), Postponed: make([]decisionJSON, len(ds.Postponed))}
	for i, d := range ds.Kept {
		resp.Kept[i] = decisionJSON{Key: d.Key, Kind: d.Key.Kind(), Title: d.Title, At: d.At}
	}
	for i, p := range ds.Postponed {
		resp.Postponed[i] = decisionJSON{Key: p.Key, Kind: p.Key.Kind(), Title: p.Title, At: p.At, Until: timePtr(p.Until)}
	}
	return resp
}

type historyJSON struct {
	Actions []actionJSON `json:"actions"`
	// More tells whether older actions follow: ?before= the last ID lists
	// them.
	More bool `json:"more"`
	// Freed is what the deletions freed in all.
	Freed int64 `json:"freed"`
}

type actionJSON struct {
	ID int64 `json:"id"`
	// Kind is a library.ActionKind.
	Kind  string      `json:"kind"`
	Key   library.Key `json:"key"`
	Title string      `json:"title"`
	// Member is who played what was unmonitored.
	Member string `json:"member,omitempty"`
	// Size is what a deletion freed.
	Size int64     `json:"size,omitempty"`
	At   time.Time `json:"at"`
}

func toActionJSON(a library.Action) actionJSON {
	return actionJSON{ID: a.ID, Kind: string(a.Kind), Key: a.Key, Title: a.Title, Member: a.Member, Size: a.Size, At: a.At}
}

type plexSignInJSON struct {
	ID int64 `json:"id"`
	// URL is the page of plex.tv where the owner lets Arrumarr sign in.
	URL       string    `json:"url"`
	ExpiresAt time.Time `json:"expiresAt"`
}

// plexAccountJSON tells whether a sign-in is done, and, once it is, the
// token it got and the account's name.
type plexAccountJSON struct {
	Done    bool   `json:"done"`
	Token   string `json:"token,omitempty"`
	Account string `json:"account,omitempty"`
}

type plexTestJSON struct {
	Name    string   `json:"name"`
	Version string   `json:"version"`
	Members []string `json:"members"`
}

// settingsJSON is the JSON form of the settings. The credentials are left
// out: Secrets tells which are set instead.
type settingsJSON struct {
	Settings settings.Settings `json:"settings"`
	Secrets  map[string]bool   `json:"secrets"`
	// Problems tells what keeps the settings from being used, by field.
	Problems settings.Problems `json:"problems"`
}

func settingsToJSON(st settings.Settings) settingsJSON {
	redacted, secrets := st.Redacted()
	problems := settings.Problems{}
	if _, err := st.Config(); err != nil {
		problems, _ = settings.AsProblems(err)
	}
	return settingsJSON{Settings: redacted, Secrets: secrets, Problems: problems}
}

// timePtr returns a pointer to t, or nil when it is zero, which JSON leaves
// out.
func timePtr(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}
