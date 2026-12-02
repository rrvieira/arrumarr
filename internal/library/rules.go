package library

import (
	"cmp"
	"slices"
	"time"
)

// Rules are what the owner set about suggestions.
type Rules struct {
	// Idle is how long an item must go without plays to be suggested.
	Idle time.Duration
	// Postpone is how long a postponed item stays off the list.
	Postpone time.Duration
}

// Decisions are what the owner decided about items.
type Decisions struct {
	// Kept holds the keys of the movies, seasons and series kept forever.
	Kept map[Key]bool
	// Postponed holds when items were last postponed.
	Postponed map[Key]time.Time
	// Queued holds the keys of the items queued for deletion, or being
	// deleted.
	Queued map[Key]bool
}

// Reason tells why an item is not suggested.
type Reason string

const (
	NoFiles         Reason = "no-files"
	Airing          Reason = "airing"
	Unwatched       Reason = "unwatched"
	WatchedRecently Reason = "watched-recently"
	Kept            Reason = "kept"
	Postponed       Reason = "postponed"
	InQueue         Reason = "queued"
	// Gone is for an item no longer in Radarr or Sonarr.
	Gone Reason = "gone"
)

// Suggestion is an item suggested for deletion.
type Suggestion struct {
	Item
	// LastPlayed is when a member last played any of it.
	LastPlayed time.Time
	// PostponedAt is when it was last postponed, zero if never.
	PostponedAt time.Time
}

// Evaluate tells whether it is to be suggested, as of now: it returns the
// suggestion, or the first reason it is not.
func Evaluate(it Item, d Decisions, r Rules, now time.Time) (Suggestion, Reason) {
	s := Suggestion{Item: it, LastPlayed: it.LastPlayed(), PostponedAt: d.Postponed[it.Key]}
	switch {
	case !it.HasFiles:
		return s, NoFiles
	case !it.Finished:
		return s, Airing
	case !slices.ContainsFunc(it.Viewings, it.Watched):
		return s, Unwatched
	case now.Sub(s.LastPlayed) <= r.Idle:
		return s, WatchedRecently
	case d.Kept[it.Key] || (it.Kind == Season && d.Kept[it.SeriesKey()]):
		return s, Kept
	case !s.PostponedAt.IsZero() && now.Before(s.PostponedAt.Add(r.Postpone)):
		return s, Postponed
	case d.Queued[it.Key]:
		return s, InQueue
	}
	return s, ""
}

// Suggest returns the items of snap to suggest for deletion as of now, those
// that free the most first.
func Suggest(snap *Snapshot, d Decisions, r Rules, now time.Time) []Suggestion {
	suggestions := []Suggestion{}
	for _, it := range snap.Items(now) {
		if s, reason := Evaluate(it, d, r, now); reason == "" {
			suggestions = append(suggestions, s)
		}
	}
	slices.SortStableFunc(suggestions, func(a, b Suggestion) int {
		return cmp.Or(cmp.Compare(b.Size, a.Size), cmp.Compare(a.Name(), b.Name()))
	})
	return suggestions
}

// Summary sums suggestions up, as the notifications tell them.
type Summary struct {
	Count int
	// New counts those not suggested when the last notification was sent.
	New  int
	Size int64

	Movies     int
	MoviesSize int64
	// Seasons counts the seasons of series.
	Seasons     int
	SeasonsSize int64
}

// Summarize sums ss up, counting as new those whose key isNew.
func Summarize(ss []Suggestion, isNew func(Key) bool) Summary {
	var sum Summary
	for _, s := range ss {
		sum.Count++
		sum.Size += s.Size
		if isNew(s.Key) {
			sum.New++
		}
		if s.Kind == Movie {
			sum.Movies++
			sum.MoviesSize += s.Size
		} else {
			sum.Seasons++
			sum.SeasonsSize += s.Size
		}
	}
	return sum
}
