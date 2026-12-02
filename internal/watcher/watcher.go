// Package watcher unmonitors in Radarr and Sonarr what the household
// watches, minutes after each play goes past Plex's watched threshold: a
// movie whole, an episode alone, so that they are neither upgraded nor
// downloaded again. It goes through Plex's history in order, each play once,
// and saves how far it went: the plays made while it was stopped are handled
// when it starts again. It never monitors anything.
package watcher

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/rrvieira/arrumarr/internal/library"
	"github.com/rrvieira/arrumarr/internal/plex"
	"github.com/rrvieira/arrumarr/internal/servarr"
)

const (
	// lookback is how long before the last play handled the history is read
	// from, for the plays Plex adds late, as those of downloads watched
	// offline: they have new IDs, but older times.
	lookback = 7 * 24 * time.Hour
)

// Plex is the media server, which tells what was played.
type Plex interface {
	History(ctx context.Context, since time.Time) ([]plex.Play, error)
	Metadata(ctx context.Context, ratingKey string) (plex.Item, bool, error)
}

// Radarr holds the movies.
type Radarr interface {
	MovieByTMDB(ctx context.Context, tmdbID int) (servarr.Movie, bool, error)
	Unmonitor(ctx context.Context, ids ...int) error
}

// Sonarr holds the series.
type Sonarr interface {
	Series(ctx context.Context) ([]servarr.Series, error)
	Episodes(ctx context.Context, seriesID int) ([]servarr.Episode, error)
	EpisodeFiles(ctx context.Context, seriesID int) ([]servarr.EpisodeFile, error)
	Unmonitor(ctx context.Context, episodeIDs ...int) error
}

// Members tells who lives in the house.
type Members interface {
	Members(ctx context.Context) ([]library.Member, error)
}

// Notifier warns the owner.
type Notifier interface {
	// NotifyFailure warns that nothing could be unmonitored since the given
	// time, and why.
	NotifyFailure(ctx context.Context, since time.Time, problem string) error
}

// Store keeps how far the history was handled, and what was done.
type Store interface {
	// Cursor reports false before the first start.
	Cursor(ctx context.Context) (library.Cursor, bool, error)
	// Advance saves c, and records actions, at once.
	Advance(ctx context.Context, c library.Cursor, actions []library.Action) error
}

// Config is what the watcher works with. It may change while the watcher
// runs.
type Config struct {
	Plex    Plex
	Radarr  Radarr
	Sonarr  Sonarr
	Members Members
	// Notifier is nil when the owner can't be warned.
	Notifier Notifier
	// Interval is how often the history is read.
	Interval time.Duration
	// WarnAfter is how long unmonitoring fails before the owner is warned.
	WarnAfter time.Duration
}

// Status tells how the watcher is doing.
type Status struct {
	// Configured is false until the watcher is given a Config.
	Configured bool
	// HandledUntil is when the latest play handled was made, zero before
	// the first start.
	HandledUntil time.Time
	// CheckedAt is when the history was last read through, and Next when
	// it is read next.
	CheckedAt time.Time
	Next      time.Time
	// FailingSince is when the failures in a row started, zero while all
	// is well, and Error the last one.
	FailingSince time.Time
	Error        string
}

// Watcher unmonitors what the household watches. Its exported fields must be
// set before calling Run, and not changed afterwards. It only works once it
// is given a Config.
type Watcher struct {
	Store  Store
	Logger *slog.Logger

	// now returns the current time, which is time.Now when nil.
	now func() time.Time

	mu     sync.Mutex
	config *Config
	wake   chan struct{}
	status Status
	// warned is true once the owner was warned of the failures in a row.
	warned bool
}

// Configure sets what the watcher works with, and has it read the history
// right away.
func (w *Watcher) Configure(cfg Config) {
	w.mu.Lock()
	w.config = &cfg
	w.status.Configured = true
	w.mu.Unlock()
	w.Wake()
}

// Wake has the watcher read the history now, rather than at the next
// interval.
func (w *Watcher) Wake() {
	w.mu.Lock()
	wake := w.wakeup()
	w.mu.Unlock()
	select {
	case wake <- struct{}{}:
	default:
		// Woken already.
	}
}

// Status returns how the watcher is doing.
func (w *Watcher) Status() Status {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.status
}

// Run reads the history at the interval of its Config, once configured,
// until ctx is done. It returns ctx.Err().
func (w *Watcher) Run(ctx context.Context) error {
	w.mu.Lock()
	wake := w.wakeup()
	w.mu.Unlock()
	if c, found, err := w.Store.Cursor(ctx); err == nil && found {
		w.mu.Lock()
		w.status.HandledUntil = c.At
		w.mu.Unlock()
	}
	for {
		var timer *time.Timer
		var due <-chan time.Time
		if cfg, ok := w.configuration(); ok {
			// A wake-up asked for this pass already.
			select {
			case <-wake:
			default:
			}
			w.pass(ctx, cfg)
			timer = time.NewTimer(cfg.Interval)
			due = timer.C
			w.mu.Lock()
			w.status.Next = w.clock().Add(cfg.Interval)
			w.mu.Unlock()
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-wake:
		case <-due:
		}
		if timer != nil {
			timer.Stop()
		}
	}
}

// pass handles the plays added since the last pass, and keeps track of the
// failures in a row, warning the owner once they last WarnAfter.
func (w *Watcher) pass(ctx context.Context, cfg Config) {
	err := w.handle(ctx, cfg)
	if ctx.Err() != nil {
		return
	}
	now := w.clock()
	w.mu.Lock()
	if err == nil {
		if !w.status.FailingSince.IsZero() {
			w.Logger.Info("unmonitoring works again")
		}
		w.status.CheckedAt = now
		w.status.FailingSince, w.status.Error, w.warned = time.Time{}, "", false
		w.mu.Unlock()
		return
	}
	if w.status.FailingSince.IsZero() {
		w.status.FailingSince = now
	}
	w.status.Error = err.Error()
	since := w.status.FailingSince
	warn := !w.warned && cfg.Notifier != nil && now.Sub(since) >= cfg.WarnAfter
	if warn {
		w.warned = true
	}
	w.mu.Unlock()

	w.Logger.Error("unmonitoring what was watched: trying again in a while", "error", err, "failingSince", since)
	if !warn {
		return
	}
	if err := cfg.Notifier.NotifyFailure(ctx, since, err.Error()); err != nil {
		w.Logger.Error("warning of the failures on Telegram", "error", err)
		w.mu.Lock()
		w.warned = false
		w.mu.Unlock()
	}
}

// handle handles the plays added to the history since the cursor, in order,
// moving the cursor past each. It stops at the first that fails, to try it
// again on the next pass.
func (w *Watcher) handle(ctx context.Context, cfg Config) error {
	cur, found, err := w.Store.Cursor(ctx)
	if err != nil {
		return err
	}
	if !found {
		return w.start(ctx, cfg)
	}
	plays, err := cfg.Plex.History(ctx, cur.At.Add(-lookback))
	if err != nil {
		return err
	}
	plays = slices.DeleteFunc(plays, func(p plex.Play) bool { return p.HistoryID <= cur.HistoryID })
	if len(plays) == 0 {
		return nil
	}
	slices.SortFunc(plays, func(a, b plex.Play) int { return cmp.Compare(a.HistoryID, b.HistoryID) })

	members, err := cfg.Members.Members(ctx)
	if err != nil {
		return fmt.Errorf("household members: %w", err)
	}
	for _, p := range plays {
		var actions []library.Action
		if member, ok := memberName(members, p.AccountID); ok && p.RatingKey != "" {
			if actions, err = w.unmonitor(ctx, cfg, p, member); err != nil {
				return fmt.Errorf("unmonitoring %s: %w", p.Title, err)
			}
		}
		next := library.Cursor{HistoryID: p.HistoryID, At: cur.At}
		if p.At.After(next.At) {
			next.At = p.At
		}
		if err := w.Store.Advance(ctx, next, actions); err != nil {
			return err
		}
		cur = next
		w.mu.Lock()
		w.status.HandledUntil = cur.At
		w.mu.Unlock()
	}
	return nil
}

// start puts the cursor at the end of the history, on the first start: the
// plays before unmonitor nothing.
func (w *Watcher) start(ctx context.Context, cfg Config) error {
	plays, err := cfg.Plex.History(ctx, time.Time{})
	if err != nil {
		return err
	}
	c := library.Cursor{At: w.clock()}
	for _, p := range plays {
		if p.HistoryID > c.HistoryID {
			c = library.Cursor{HistoryID: p.HistoryID, At: p.At}
		}
	}
	if err := w.Store.Advance(ctx, c, nil); err != nil {
		return err
	}
	w.Logger.Info("first start: the plays from now on unmonitor what was played, those before unmonitor nothing", "plays", len(plays))
	w.mu.Lock()
	w.status.HandledUntil = c.At
	w.mu.Unlock()
	return nil
}

// unmonitor unmonitors what p played, as member, and returns what it did.
// It does nothing to what is no longer in the library, or unmonitored
// already.
func (w *Watcher) unmonitor(ctx context.Context, cfg Config, p plex.Play, member string) ([]library.Action, error) {
	it, found, err := cfg.Plex.Metadata(ctx, p.RatingKey)
	if err != nil || !found {
		return nil, err
	}
	switch it.Type {
	case "movie":
		return w.unmonitorMovie(ctx, cfg, it, member)
	case "episode":
		return w.unmonitorEpisodes(ctx, cfg, it, member)
	}
	return nil, nil
}

func (w *Watcher) unmonitorMovie(ctx context.Context, cfg Config, it plex.Item, member string) ([]library.Action, error) {
	if it.TMDBID == 0 {
		return nil, nil
	}
	m, found, err := cfg.Radarr.MovieByTMDB(ctx, it.TMDBID)
	if err != nil || !found || !m.Monitored {
		return nil, err
	}
	if err := cfg.Radarr.Unmonitor(ctx, m.ID); err != nil {
		return nil, err
	}
	title := m.Title
	if m.Year > 0 {
		title = fmt.Sprintf("%s (%d)", m.Title, m.Year)
	}
	w.Logger.Info("unmonitored a movie", "movie", title, "watchedBy", member)
	return []library.Action{{
		Kind:   library.Unmonitored,
		Key:    library.MovieKey(m.TMDBID),
		Title:  title,
		Member: member,
		At:     w.clock(),
	}}, nil
}

// unmonitorEpisodes unmonitors the episodes of the files of it: the series
// is the one whose folder holds them.
func (w *Watcher) unmonitorEpisodes(ctx context.Context, cfg Config, it plex.Item, member string) ([]library.Action, error) {
	shows, err := cfg.Sonarr.Series(ctx)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(shows, func(sr servarr.Series) bool {
		return sr.Path != "" && slices.ContainsFunc(it.Files, func(f string) bool {
			return strings.HasPrefix(path.Clean(f), path.Clean(sr.Path)+"/")
		})
	})
	if i < 0 {
		return nil, nil
	}
	sr := shows[i]
	files, err := cfg.Sonarr.EpisodeFiles(ctx, sr.ID)
	if err != nil {
		return nil, err
	}
	var fileIDs []int
	for _, f := range files {
		if slices.ContainsFunc(it.Files, func(p string) bool { return path.Clean(p) == path.Clean(f.Path) }) {
			fileIDs = append(fileIDs, f.ID)
		}
	}
	if len(fileIDs) == 0 {
		return nil, nil
	}
	episodes, err := cfg.Sonarr.Episodes(ctx, sr.ID)
	if err != nil {
		return nil, err
	}
	var ids []int
	var actions []library.Action
	for _, e := range episodes {
		if !e.Monitored || e.FileID == 0 || !slices.Contains(fileIDs, e.FileID) {
			continue
		}
		ids = append(ids, e.ID)
		actions = append(actions, library.Action{
			Kind:   library.Unmonitored,
			Key:    library.SeasonKey(sr.TVDBID, e.Season),
			Title:  fmt.Sprintf("%s S%02dE%02d", sr.Title, e.Season, e.Number),
			Member: member,
			At:     w.clock(),
		})
	}
	if len(ids) == 0 {
		return nil, nil
	}
	if err := cfg.Sonarr.Unmonitor(ctx, ids...); err != nil {
		return nil, err
	}
	for _, a := range actions {
		w.Logger.Info("unmonitored an episode", "episode", a.Title, "watchedBy", member)
	}
	return actions, nil
}

func memberName(members []library.Member, accountID int64) (string, bool) {
	i := slices.IndexFunc(members, func(m library.Member) bool { return m.AccountID == accountID })
	if i < 0 {
		return "", false
	}
	return members[i].Name, true
}

// configuration returns the Config, and false until there is one.
func (w *Watcher) configuration() (Config, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.config == nil {
		return Config{}, false
	}
	return *w.config, true
}

// wakeup returns the channel that wakes Run. w.mu must be held.
func (w *Watcher) wakeup() chan struct{} {
	if w.wake == nil {
		w.wake = make(chan struct{}, 1)
	}
	return w.wake
}

func (w *Watcher) clock() time.Time {
	if w.now != nil {
		return w.now()
	}
	return time.Now()
}
