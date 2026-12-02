package cleaner

import (
	"context"
	"fmt"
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
	status, problem, size := c.deleteItem(ctx, cfg, d)
	if ctx.Err() != nil {
		// It is queued again on the next start, and checked again.
		return
	}

	now := c.clock()
	d.Status, d.Error, d.FinishedAt = status, problem, now
	var action *library.Action
	switch status {
	case library.StatusDeleted:
		d.Size = size
		action = &library.Action{Kind: library.Deleted, Key: d.Key, Title: d.Title, Size: size, At: now}
		c.mu.Lock()
		if c.snapshot != nil {
			c.snapshot = c.snapshot.Without(d.Key)
		}
		c.mu.Unlock()
		c.Logger.Info("deleted", "item", d.Title, "size", size)
	case library.StatusSkipped:
		c.Logger.Info("not deleted", "item", d.Title, "reason", problem)
	default:
		c.Logger.Error("deleting failed", "item", d.Title, "error", problem)
	}
	if err := c.Store.FinishDeletion(ctx, d, action); err != nil {
		c.Logger.Error("recording a deletion", "item", d.Title, "error", err)
	}
}

// deleteItem deletes the item of d, once it checked that it still is to be: it
// still meets the conditions of a suggestion, and nobody is playing it. It
// returns how that went, why if it wasn't deleted, and what was freed.
// c.scanning must be held.
func (c *Cleaner) deleteItem(ctx context.Context, cfg Config, d library.Deletion) (library.DeletionStatus, string, int64) {
	snap := c.current()
	if snap == nil || c.clock().Sub(snap.At) > fresh {
		var err error
		if snap, err = c.scanLocked(ctx, cfg); err != nil {
			return library.StatusFailed, "Couldn't check that it still is to be deleted: " + err.Error(), 0
		}
	}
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
