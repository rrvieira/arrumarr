package cleaner

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/rrvieira/arrumarr/internal/library"
)

// retryQueue is how soon the queue is looked at again after failing to.
const retryQueue = time.Minute

// queueLoop deletes the items queued, one at a time, in the order they were
// queued.
func (c *Cleaner) queueLoop(ctx context.Context) error {
	for {
		var retry <-chan time.Time
		if cfg, ok := c.configuration(); ok {
			d, found, err := c.Store.NextQueued(ctx)
			switch {
			case err != nil:
				if ctx.Err() != nil {
					return ctx.Err()
				}
				c.Logger.Error("reading the deletion queue", "error", err)
				retry = time.After(retryQueue)
			case found:
				c.process(ctx, cfg, d)
				continue
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-c.wakeQueue:
		case <-retry:
		}
	}
}

// process deletes the queued item of d, if it still is to be, and records
// how that went.
func (c *Cleaner) process(ctx context.Context, cfg Config, d library.Deletion) {
	c.scanning.Lock()
	defer c.scanning.Unlock()

	started, err := c.Store.StartDeletion(ctx, d.ID)
	if err != nil || !started {
		if err != nil && ctx.Err() == nil {
			c.Logger.Error("starting a deletion", "item", d.Title, "error", err)
		}
		return
	}
	c.Logger.Info("deleting", "item", d.Title)
	o := c.deleteItem(ctx, cfg, d)
	if ctx.Err() != nil {
		// It is queued again on the next start, and checked again.
		return
	}

	now := c.clock()
	d.Status, d.Error, d.FinishedAt = o.status, o.problem, now
	var actions []library.Action
	switch o.status {
	case library.StatusDeleted:
		d.Size = o.size
		actions = append(actions, library.Action{Kind: library.Deleted, Key: d.Key, Title: d.Title, Size: o.size, At: now})
		c.mu.Lock()
		if c.snapshot != nil {
			c.snapshot = c.snapshot.Without(d.Key)
		}
		c.mu.Unlock()
		c.Logger.Info("deleted", "item", d.Title, "size", o.size)
	case library.StatusSkipped:
		c.Logger.Info("not deleted", "item", d.Title, "reason", o.problem)
	default:
		c.Logger.Error("deleting failed", "item", d.Title, "error", o.problem)
	}
	if err := c.Store.FinishDeletion(ctx, d, actions); err != nil {
		c.Logger.Error("recording a deletion", "item", d.Title, "error", err)
	}
}

// outcome is how a deletion went.
type outcome struct {
	status library.DeletionStatus
	// problem tells why it wasn't deleted.
	problem string
	// size is what was freed.
	size int64
}

// deleteItem deletes the item of d, or removes the empty series of d from
// Sonarr, once it checked that it still is to be. c.scanning must be held.
func (c *Cleaner) deleteItem(ctx context.Context, cfg Config, d library.Deletion) outcome {
	snap, err := c.fresh(ctx, cfg)
	if err != nil {
		return outcome{status: library.StatusFailed, problem: "Couldn't check that it still is to be deleted: " + err.Error()}
	}
	if d.Kind == library.Series {
		return c.removeSeries(ctx, cfg, snap, d)
	}
	status, problem, size := c.deleteChecked(ctx, cfg, snap, d)
	return outcome{status: status, problem: problem, size: size}
}

// fresh returns a snapshot under a minute old, scanning if need be.
// c.scanning must be held.
func (c *Cleaner) fresh(ctx context.Context, cfg Config) (*library.Snapshot, error) {
	if snap := c.current(); snap != nil && c.clock().Sub(snap.At) <= fresh {
		return snap, nil
	}
	return c.scanLocked(ctx, cfg)
}

// removeSeries removes the series of d from Sonarr, with its folder, if it
// still is empty.
func (c *Cleaner) removeSeries(ctx context.Context, cfg Config, snap *library.Snapshot, d library.Deletion) outcome {
	i := slices.IndexFunc(snap.Empty, func(e library.EmptySeries) bool { return e.Key() == d.Key })
	if i < 0 {
		return outcome{status: library.StatusSkipped, problem: "It isn't empty anymore, or no longer in Sonarr: it has files, or episodes monitored."}
	}
	if err := cfg.Sonarr.DeleteSeries(ctx, snap.Empty[i].SonarrID); err != nil {
		return outcome{status: library.StatusFailed, problem: err.Error()}
	}
	return outcome{status: library.StatusDeleted}
}

// deleteChecked deletes the item of d, once it checked against snap that it
// still is to be: it still meets the conditions of a suggestion, and nobody
// is playing it. It returns how that went, why if it wasn't deleted, and
// what was freed.
func (c *Cleaner) deleteChecked(ctx context.Context, cfg Config, snap *library.Snapshot, d library.Deletion) (library.DeletionStatus, string, int64) {
	now := c.clock()
	it, found := snap.Item(d.Key, now)
	if !found {
		return library.StatusSkipped, "It is no longer in Radarr or Sonarr.", 0
	}
	decisions, err := c.Store.Decisions(ctx)
	if err != nil {
		return library.StatusFailed, "Couldn't check that it still is to be deleted: " + err.Error(), 0
	}
	delete(decisions.Queued, d.Key)
	if s, reason := library.Evaluate(it, decisions, cfg.Rules, now); reason != "" {
		return library.StatusSkipped, explain(reason, s, cfg.Rules), 0
	}

	playing, err := cfg.Plex.Playing(ctx)
	if err != nil {
		return library.StatusFailed, "Couldn't check that nobody is playing it: " + err.Error(), 0
	}
	for _, rk := range playing {
		if snap.RatingKeys[rk] == d.Key {
			return library.StatusSkipped, "Someone was playing it.", 0
		}
	}

	switch it.Kind {
	case library.Movie:
		err = cfg.Radarr.DeleteMovie(ctx, it.RadarrID)
	case library.Season:
		err = deleteSeason(ctx, cfg.Sonarr, it)
	}
	if err != nil {
		return library.StatusFailed, err.Error(), 0
	}
	return library.StatusDeleted, "", it.Size
}

// deleteSeason unmonitors the episodes of the season, so that Sonarr doesn't
// download them again, then deletes their files. Its season and series stay
// monitored as they were, so the episodes added later, to this season or
// others, are downloaded as before.
func deleteSeason(ctx context.Context, sonarr Sonarr, it library.Item) error {
	if err := sonarr.Unmonitor(ctx, it.EpisodeIDs...); err != nil {
		return err
	}
	for _, id := range it.FileIDs {
		if err := sonarr.DeleteEpisodeFile(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

// explain tells the owner why an item queued was not deleted after all.
func explain(reason library.Reason, s library.Suggestion, rules library.Rules) string {
	switch reason {
	case library.NoFiles:
		return "Its files were gone already."
	case library.Airing:
		return "The season isn't over anymore."
	case library.Unwatched:
		return "Nobody in the household has watched it whole anymore."
	case library.WatchedRecently:
		return fmt.Sprintf("Watched again on %s, less than %d days ago.", s.LastPlayed.Format("2 Jan 2006"), int(rules.Idle.Hours()/24))
	case library.Kept:
		return "It was kept forever meanwhile."
	case library.Postponed:
		return "It was postponed meanwhile."
	}
	return string(reason)
}
