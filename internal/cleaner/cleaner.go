// Package cleaner suggests what to delete from the library, and deletes
// what the owner chooses to, one item at a time. It scans the library
// hourly, with the free space of its disks, and tells the owner on Telegram
// of new suggestions, at most once per interval, and when free space runs
// low.
package cleaner

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/rrvieira/arrumarr/internal/library"
	"github.com/rrvieira/arrumarr/internal/scanner"
	"github.com/rrvieira/arrumarr/internal/servarr"
)

const (
	// scanInterval is how often the library is scanned.
	scanInterval = time.Hour
	// retryInterval is how soon a scan that failed is tried again.
	retryInterval = 10 * time.Minute
	// fresh is how old a scan may be for a deletion to be checked against
	// it: a queue of deletions scans once, not for each.
	fresh = time.Minute
	// recent is how long finished deletions stay in the queue shown.
	recent = 24 * time.Hour
)

var (
	// ErrNotConfigured is returned before the cleaner is given a Config.
	ErrNotConfigured = errors.New("cleaner: not configured")
	// ErrNotRunning is returned by Refresh when Run is not running.
	ErrNotRunning = errors.New("cleaner: not running")
	// ErrNotScanned is returned before the first scan of the library.
	ErrNotScanned = errors.New("the library wasn't scanned yet")
	// ErrNotFound is returned for a decision or deletion that doesn't
	// exist.
	ErrNotFound = errors.New("not found")
	// ErrNotQueued is returned when removing from the queue a deletion that
	// started already.
	ErrNotQueued = errors.New("its deletion started already")
)

// NotSuggestedError is returned when deciding about an item that isn't
// suggested, or no longer is.
type NotSuggestedError struct {
	Key library.Key
}

func (e *NotSuggestedError) Error() string {
	return fmt.Sprintf("%s isn't suggested: reload the suggestions", e.Key)
}

// Plex is the media server, which tells what was played and is playing.
type Plex interface {
	scanner.Plex
	Playing(ctx context.Context) ([]string, error)
}

// Radarr holds the movies.
type Radarr interface {
	scanner.Radarr
	DeleteMovie(ctx context.Context, id int) error
	Disks(ctx context.Context) ([]servarr.Disk, error)
}

// Sonarr holds the series.
type Sonarr interface {
	scanner.Sonarr
	Disks(ctx context.Context) ([]servarr.Disk, error)
	Unmonitor(ctx context.Context, episodeIDs ...int) error
	DeleteEpisodeFile(ctx context.Context, id int) error
	DeleteSeries(ctx context.Context, id int) error
}

// Notifier tells the owner of suggestions, with the free space of the
// disks, and warns when it runs low.
type Notifier interface {
	NotifySuggestions(ctx context.Context, sum library.Summary, disks []library.Disk) error
	// NotifyLowSpace warns that the disks below threshold are low, with
	// what the suggestions would free.
	NotifyLowSpace(ctx context.Context, disks []library.Disk, threshold int64, sum library.Summary) error
}

// Store keeps the owner's decisions, the deletions, and when suggestions
// were last notified.
type Store interface {
	Decisions(ctx context.Context) (library.Decisions, error)
	Keep(ctx context.Context, d library.Decision) error
	// Unkeep reports false when the key wasn't kept.
	Unkeep(ctx context.Context, key library.Key) (bool, error)
	// Postpone postpones each item, and forgets that it was in the last
	// notification: when it comes back, it is new again.
	Postpone(ctx context.Context, ds []library.Decision) error
	// Unpostpone reports false when the key wasn't postponed.
	Unpostpone(ctx context.Context, key library.Key) (bool, error)
	Kept(ctx context.Context) ([]library.Decision, error)
	Postponed(ctx context.Context) ([]library.Decision, error)

	// Enqueue queues the deletions, in order, but those of items queued
	// already.
	Enqueue(ctx context.Context, ds []library.Deletion) error
	// Unqueue removes a queued deletion. It reports false when there is no
	// such deletion, and returns it unchanged when it isn't queued.
	Unqueue(ctx context.Context, id int64) (library.Deletion, bool, error)
	// NextQueued reports false when the queue is empty.
	NextQueued(ctx context.Context) (library.Deletion, bool, error)
	// StartDeletion reports false when the deletion isn't queued anymore.
	StartDeletion(ctx context.Context, id int64) (bool, error)
	// FinishDeletion records how a deletion ended, and the actions it took,
	// at once.
	FinishDeletion(ctx context.Context, d library.Deletion, actions []library.Action) error
	// Begin records that the deletion with the given ID starts changing
	// Radarr or Sonarr.
	Begin(ctx context.Context, id int64) error
	// Requeue queues the deletion with the given ID again, at the end of
	// the queue, telling why.
	Requeue(ctx context.Context, id int64, problem string) error
	// RequeueDeleting queues again the deletions a stop interrupted.
	RequeueDeleting(ctx context.Context) (int, error)
	// Deletions returns those queued or being deleted, and those finished
	// since the given time, in the order they were queued.
	Deletions(ctx context.Context, since time.Time) ([]library.Deletion, error)
	// Failures returns the last deletion of each item, when it failed.
	Failures(ctx context.Context) (map[library.Key]library.Deletion, error)

	// Notification reports false when none was ever sent.
	Notification(ctx context.Context) (library.Notification, bool, error)
	SaveNotification(ctx context.Context, n library.Notification) error
	// LowSpaceWarned tells whether the owner was warned that free space is
	// low, since it last was not.
	LowSpaceWarned(ctx context.Context) (bool, error)
	SaveLowSpaceWarned(ctx context.Context, warned bool) error
}

// Config is what the cleaner works with. It may change while the cleaner
// runs.
type Config struct {
	Plex    Plex
	Radarr  Radarr
	Sonarr  Sonarr
	Members scanner.Members
	// Notifier is nil when the owner isn't told of suggestions.
	Notifier Notifier
	Rules    library.Rules
	// NotifyInterval is the least time between two notifications.
	NotifyInterval time.Duration
	// LowSpace is the free space, in bytes, below which a disk is low, 0
	// for never.
	LowSpace int64
}

// Status tells how the scans go.
type Status struct {
	// Configured is false until the cleaner is given a Config.
	Configured bool
	Scanning   bool
	// ScannedAt is when the scan that the suggestions come from started,
	// zero before the first.
	ScannedAt time.Time
	NextScan  time.Time
	// ScanError tells why the last scan failed, if it did.
	ScanError string
}

// Cleaner suggests what to delete, and deletes what it is told. Its
// exported fields must be set before calling Run, and not changed
// afterwards. It only works once it is given a Config.
type Cleaner struct {
	Store  Store
	Logger *slog.Logger

	// now returns the current time, which is time.Now when nil.
	now func() time.Time

	// scanning serializes the scans, and the deletions with them, so that a
	// deletion is checked against a scan that saw it whole.
	scanning sync.Mutex
	// warning serializes the checks of the free space, so that the owner is
	// warned once.
	warning sync.Mutex

	mu       sync.Mutex
	config   *Config
	ctx      context.Context
	snapshot *library.Snapshot
	// disks are the disks of the library as last read, nil before.
	disks     []library.Disk
	inScan    bool
	nextScan  time.Time
	scanError string
	wakeScan  chan struct{}
	wakeQueue chan struct{}
}

// Configure sets what the cleaner works with, and scans the library again.
func (c *Cleaner) Configure(cfg Config) {
	c.mu.Lock()
	c.config = &cfg
	c.wakeups()
	c.mu.Unlock()
	wake(c.wakeScan)
	wake(c.wakeQueue)
}

// Status returns how the scans go.
func (c *Cleaner) Status() Status {
	c.mu.Lock()
	defer c.mu.Unlock()
	st := Status{Configured: c.config != nil, Scanning: c.inScan, NextScan: c.nextScan, ScanError: c.scanError}
	if c.snapshot != nil {
		st.ScannedAt = c.snapshot.At
	}
	return st
}

// Run scans the library hourly and deletes what is queued, once
// configured, until ctx is done. It returns ctx.Err().
func (c *Cleaner) Run(ctx context.Context) error {
	c.mu.Lock()
	c.ctx = ctx
	c.wakeups()
	c.mu.Unlock()
	if n, err := c.Store.RequeueDeleting(ctx); err != nil {
		return err
	} else if n > 0 {
		c.Logger.Warn("deletions interrupted by a stop are queued again", "deletions", n)
	}
	g, ctx := errgroup.WithContext(ctx)
	g.Go(func() error { return c.scanLoop(ctx) })
	g.Go(func() error { return c.queueLoop(ctx) })
	return g.Wait()
}

// Refresh scans the library now, and notifies what is new, as a scheduled
// scan does. It runs on Run's context, so that a client hanging up doesn't
// cut it short.
func (c *Cleaner) Refresh(ctx context.Context) error {
	cfg, ok := c.configuration()
	if !ok {
		return ErrNotConfigured
	}
	c.mu.Lock()
	runCtx := c.ctx
	c.mu.Unlock()
	if runCtx == nil || runCtx.Err() != nil {
		return ErrNotRunning
	}
	done := make(chan error, 1)
	go func() { done <- c.scanAndNotify(runCtx, cfg) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *Cleaner) scanLoop(ctx context.Context) error {
	for {
		var timer *time.Timer
		var due <-chan time.Time
		if cfg, ok := c.configuration(); ok {
			// A wake-up asked for this scan already.
			drain(c.wakeScan)
			next := c.clock().Add(scanInterval)
			if err := c.scanAndNotify(ctx, cfg); err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				next = c.clock().Add(retryInterval)
			}
			c.mu.Lock()
			c.nextScan = next
			c.mu.Unlock()
			timer = time.NewTimer(next.Sub(c.clock()))
			due = timer.C
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-c.wakeScan:
		case <-due:
		}
		if timer != nil {
			timer.Stop()
		}
	}
}

// scanAndNotify scans the library, and tells the owner of new suggestions
// when it is time to.
func (c *Cleaner) scanAndNotify(ctx context.Context, cfg Config) error {
	c.scanning.Lock()
	snap, err := c.scanLocked(ctx, cfg)
	c.scanning.Unlock()
	if err != nil {
		return err
	}
	if cfg.Notifier != nil {
		if err := c.notify(ctx, cfg, snap); err != nil && ctx.Err() == nil {
			c.Logger.Error("notifying the suggestions", "error", err)
		}
	}
	c.checkSpace(ctx, cfg)
	return nil
}

// scanLocked scans the library, and keeps the snapshot. c.scanning must be
// held.
func (c *Cleaner) scanLocked(ctx context.Context, cfg Config) (*library.Snapshot, error) {
	c.mu.Lock()
	c.inScan = true
	c.mu.Unlock()
	start := c.clock()
	snap, err := scanner.Scan(ctx, scanner.Sources{Plex: cfg.Plex, Radarr: cfg.Radarr, Sonarr: cfg.Sonarr, Members: cfg.Members}, start)
	if err == nil {
		c.readDisks(ctx, cfg)
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	c.inScan = false
	if err != nil {
		if ctx.Err() == nil {
			c.scanError = err.Error()
			c.Logger.Error("scanning the library", "error", err)
		}
		return nil, err
	}
	c.snapshot, c.scanError = snap, ""
	seasons := 0
	for _, sr := range snap.Series {
		seasons += len(sr.Seasons)
	}
	c.Logger.Debug("scanned the library", "movies", len(snap.Movies), "seasons", seasons,
		"took", c.clock().Sub(start).Round(time.Millisecond))
	return snap, nil
}

// notify tells the owner of the suggestions when some are new, unless the
// last notification is too recent.
func (c *Cleaner) notify(ctx context.Context, cfg Config, snap *library.Snapshot) error {
	suggestions, err := c.suggest(ctx, cfg, snap)
	if err != nil {
		return err
	}
	last, sent, err := c.Store.Notification(ctx)
	if err != nil {
		return err
	}
	sum := library.Summarize(suggestions, func(k library.Key) bool { return !slices.Contains(last.Keys, k) })
	now := c.clock()
	if sum.New == 0 || (sent && now.Sub(last.SentAt) < cfg.NotifyInterval) {
		return nil
	}
	if err := cfg.Notifier.NotifySuggestions(ctx, sum, c.currentDisks()); err != nil {
		return err
	}
	c.Logger.Info("suggestions notified", "suggestions", sum.Count, "new", sum.New)
	n := library.Notification{SentAt: now, Keys: make([]library.Key, len(suggestions))}
	for i, s := range suggestions {
		n.Keys[i] = s.Key
	}
	return c.Store.SaveNotification(ctx, n)
}

// readDisks reads the disks of the library, from Radarr's root folders and
// Sonarr's. When that fails, those read last stand: they only tell how full
// the disks are.
func (c *Cleaner) readDisks(ctx context.Context, cfg Config) {
	var ds []library.Disk
	err := func() error {
		movies, err := cfg.Radarr.Disks(ctx)
		if err != nil {
			return err
		}
		tv, err := cfg.Sonarr.Disks(ctx)
		if err != nil {
			return err
		}
		for _, d := range movies {
			ds = append(ds, library.Disk{Free: d.Free, Total: d.Total, Movies: true})
		}
		for _, d := range tv {
			ds = append(ds, library.Disk{Free: d.Free, Total: d.Total, TV: true})
		}
		return nil
	}()
	if err != nil {
		if ctx.Err() == nil {
			c.Logger.Error("reading the free space", "error", err)
		}
		return
	}
	c.mu.Lock()
	c.disks = library.MergeDisks(ds)
	c.mu.Unlock()
}

// checkSpace warns the owner once when a disk of the library has less free
// space than the threshold, and again only once none has.
func (c *Cleaner) checkSpace(ctx context.Context, cfg Config) {
	if err := c.warnLowSpace(ctx, cfg); err != nil && ctx.Err() == nil {
		c.Logger.Error("warning of low free space", "error", err)
	}
}

func (c *Cleaner) warnLowSpace(ctx context.Context, cfg Config) error {
	c.warning.Lock()
	defer c.warning.Unlock()
	disks := c.currentDisks()
	if disks == nil {
		return nil
	}
	low := slices.ContainsFunc(disks, func(d library.Disk) bool { return d.Low(cfg.LowSpace) })
	warned, err := c.Store.LowSpaceWarned(ctx)
	if err != nil {
		return err
	}
	switch {
	case !low && warned:
		return c.Store.SaveLowSpaceWarned(ctx, false)
	case low && !warned && cfg.Notifier != nil:
		var sum library.Summary
		if snap := c.current(); snap != nil {
			suggestions, err := c.suggest(ctx, cfg, snap)
			if err != nil {
				return err
			}
			sum = library.Summarize(suggestions, func(library.Key) bool { return false })
		}
		if err := cfg.Notifier.NotifyLowSpace(ctx, disks, cfg.LowSpace, sum); err != nil {
			return err
		}
		c.Logger.Warn("low free space notified", "threshold", cfg.LowSpace)
		return c.Store.SaveLowSpaceWarned(ctx, true)
	}
	return nil
}

// suggest returns the suggestions of snap, as of now.
func (c *Cleaner) suggest(ctx context.Context, cfg Config, snap *library.Snapshot) ([]library.Suggestion, error) {
	d, err := c.Store.Decisions(ctx)
	if err != nil {
		return nil, err
	}
	return library.Suggest(snap, d, cfg.Rules, c.clock()), nil
}

// Suggestion is a suggestion, and why deleting it last failed, if it did.
type Suggestion struct {
	library.Suggestion
	Failure *library.Deletion
}

// List is what the owner decides from.
type List struct {
	Suggestions []Suggestion
	// ScannedAt is when the scan that found them started.
	ScannedAt time.Time
	// Members are those of the household then.
	Members []library.Member
	// Queue holds the deletions queued and under way, and those finished
	// lately.
	Queue []library.Deletion
	// Empty are the series Sonarr has nothing left to do with, to remove,
	// but those queued for it.
	Empty []library.EmptySeries
	// Disks are those of the library, as last read: none before.
	Disks []library.Disk
	// LowSpace is the free space below which a disk is low, 0 for never.
	LowSpace int64
}

// Suggestions returns the current suggestions, and the queue of deletions.
// The suggestions are those of the last scan, as the decisions stand now.
func (c *Cleaner) Suggestions(ctx context.Context) (List, error) {
	cfg, ok := c.configuration()
	if !ok {
		return List{}, ErrNotConfigured
	}
	queue, err := c.Store.Deletions(ctx, c.clock().Add(-recent))
	if err != nil {
		return List{}, err
	}
	list := List{Suggestions: []Suggestion{}, Queue: queue, Empty: []library.EmptySeries{}, Disks: c.currentDisks(), LowSpace: cfg.LowSpace}
	if list.Disks == nil {
		list.Disks = []library.Disk{}
	}
	snap := c.current()
	if snap == nil {
		return list, nil
	}
	suggestions, err := c.suggest(ctx, cfg, snap)
	if err != nil {
		return List{}, err
	}
	failures, err := c.Store.Failures(ctx)
	if err != nil {
		return List{}, err
	}
	for _, s := range suggestions {
		var failure *library.Deletion
		if f, ok := failures[s.Key]; ok {
			failure = &f
		}
		list.Suggestions = append(list.Suggestions, Suggestion{Suggestion: s, Failure: failure})
	}
	decisions, err := c.Store.Decisions(ctx)
	if err != nil {
		return List{}, err
	}
	list.ScannedAt, list.Members, list.Empty = snap.At, snap.Members, snap.EmptySeries(decisions)
	return list, nil
}

// suggested returns the current suggestions with the given keys, or a
// *NotSuggestedError for the first that isn't one.
func (c *Cleaner) suggested(ctx context.Context, keys []library.Key) ([]library.Suggestion, error) {
	cfg, ok := c.configuration()
	if !ok {
		return nil, ErrNotConfigured
	}
	snap := c.current()
	if snap == nil {
		return nil, ErrNotScanned
	}
	all, err := c.suggest(ctx, cfg, snap)
	if err != nil {
		return nil, err
	}
	var found []library.Suggestion
	for _, k := range keys {
		i := slices.IndexFunc(all, func(s library.Suggestion) bool { return s.Key == k })
		if i < 0 {
			return nil, &NotSuggestedError{Key: k}
		}
		if !slices.ContainsFunc(found, func(s library.Suggestion) bool { return s.Key == k }) {
			found = append(found, all[i])
		}
	}
	return found, nil
}

// Delete queues for deletion, in that order, the suggestions and the empty
// series with the given keys: those of the series are removed from Sonarr.
// It returns a *NotSuggestedError for a key that is neither.
func (c *Cleaner) Delete(ctx context.Context, keys []library.Key) error {
	var items, series []library.Key
	for _, k := range keys {
		if k.Kind() == library.Series {
			series = append(series, k)
		} else {
			items = append(items, k)
		}
	}
	suggestions, err := c.suggested(ctx, items)
	if err != nil {
		return err
	}
	var ds []library.Deletion
	for _, s := range suggestions {
		ds = append(ds, library.Deletion{Key: s.Key, Kind: s.Kind, Title: s.Name(), Size: s.Size, Status: library.StatusQueued, QueuedAt: c.clock()})
	}
	if len(series) > 0 {
		decisions, err := c.Store.Decisions(ctx)
		if err != nil {
			return err
		}
		empty := c.current().EmptySeries(decisions)
		for _, k := range series {
			i := slices.IndexFunc(empty, func(e library.EmptySeries) bool { return e.Key() == k })
			if i < 0 {
				return &NotSuggestedError{Key: k}
			}
			ds = append(ds, library.Deletion{Key: k, Kind: library.Series, Title: empty[i].Name(), Status: library.StatusQueued, QueuedAt: c.clock()})
		}
	}
	for _, d := range ds {
		c.Logger.Info("queued for deletion", "item", d.Title)
	}
	if err := c.Store.Enqueue(ctx, ds); err != nil {
		return err
	}
	c.mu.Lock()
	c.wakeups()
	c.mu.Unlock()
	wake(c.wakeQueue)
	return nil
}

// Postpone takes the suggestions with the given keys off the list for the
// postponement period.
func (c *Cleaner) Postpone(ctx context.Context, keys []library.Key) error {
	suggestions, err := c.suggested(ctx, keys)
	if err != nil {
		return err
	}
	ds := make([]library.Decision, len(suggestions))
	for i, s := range suggestions {
		ds[i] = library.Decision{Key: s.Key, Title: s.Name(), At: c.clock()}
	}
	return c.Store.Postpone(ctx, ds)
}

// Keep keeps the suggestion with the given key forever, or, for a season,
// its whole series, future seasons included.
func (c *Cleaner) Keep(ctx context.Context, key library.Key, wholeSeries bool) error {
	suggestions, err := c.suggested(ctx, []library.Key{key})
	if err != nil {
		return err
	}
	s := suggestions[0]
	d := library.Decision{Key: s.Key, Title: s.Name(), At: c.clock()}
	if wholeSeries && s.Kind == library.Season {
		d.Key, d.Title = s.SeriesKey(), s.Title
	}
	return c.Store.Keep(ctx, d)
}

// Unkeep undoes keeping the item or series with the given key.
func (c *Cleaner) Unkeep(ctx context.Context, key library.Key) error {
	found, err := c.Store.Unkeep(ctx, key)
	if err == nil && !found {
		err = ErrNotFound
	}
	return err
}

// Unpostpone undoes postponing the item with the given key.
func (c *Cleaner) Unpostpone(ctx context.Context, key library.Key) error {
	found, err := c.Store.Unpostpone(ctx, key)
	if err == nil && !found {
		err = ErrNotFound
	}
	return err
}

// Unqueue removes the deletion with the given ID from the queue, unless it
// started already.
func (c *Cleaner) Unqueue(ctx context.Context, id int64) error {
	d, found, err := c.Store.Unqueue(ctx, id)
	switch {
	case err != nil:
		return err
	case !found:
		return ErrNotFound
	case d.Status != library.StatusQueued:
		return ErrNotQueued
	}
	c.Logger.Info("removed from the deletion queue", "item", d.Title)
	return nil
}

// Postponement is an item postponed, and when it may come back.
type Postponement struct {
	library.Decision
	Until time.Time
}

// Decisions are the items kept forever, and those postponed, which are off
// the list.
type Decisions struct {
	Kept      []library.Decision
	Postponed []Postponement
}

// Decisions returns the items kept forever, and those still postponed.
func (c *Cleaner) Decisions(ctx context.Context) (Decisions, error) {
	cfg, ok := c.configuration()
	if !ok {
		return Decisions{}, ErrNotConfigured
	}
	kept, err := c.Store.Kept(ctx)
	if err != nil {
		return Decisions{}, err
	}
	postponed, err := c.Store.Postponed(ctx)
	if err != nil {
		return Decisions{}, err
	}
	ds := Decisions{Kept: kept, Postponed: []Postponement{}}
	now := c.clock()
	for _, p := range postponed {
		if until := p.At.Add(cfg.Rules.Postpone); now.Before(until) {
			ds.Postponed = append(ds.Postponed, Postponement{Decision: p, Until: until})
		}
	}
	return ds, nil
}

func (c *Cleaner) current() *library.Snapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.snapshot
}

// currentDisks returns the disks as last read, nil before.
func (c *Cleaner) currentDisks() []library.Disk {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.disks)
}

// configuration returns the Config, and false until there is one.
func (c *Cleaner) configuration() (Config, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.config == nil {
		return Config{}, false
	}
	return *c.config, true
}

// wakeups makes the channels that wake the loops. c.mu must be held.
func (c *Cleaner) wakeups() {
	if c.wakeScan == nil {
		c.wakeScan = make(chan struct{}, 1)
		c.wakeQueue = make(chan struct{}, 1)
	}
}

func (c *Cleaner) clock() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

func wake(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
		// Woken already.
	}
}

func drain(ch chan struct{}) {
	select {
	case <-ch:
	default:
	}
}
