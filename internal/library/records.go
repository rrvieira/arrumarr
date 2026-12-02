package library

import "time"

// Decision is an item kept forever, or postponed.
type Decision struct {
	Key Key
	// Title names the item as it was when decided.
	Title string
	At    time.Time
}

// DeletionStatus is where a deletion stands. The strings are stored: they
// must not change.
type DeletionStatus string

const (
	StatusQueued   DeletionStatus = "queued"
	StatusDeleting DeletionStatus = "deleting"
	StatusDeleted  DeletionStatus = "deleted"
	// StatusSkipped is for an item that no longer met the conditions of a
	// suggestion when its turn came, or was being played: nothing was
	// deleted.
	StatusSkipped DeletionStatus = "skipped"
	// StatusFailed is for an item Radarr or Sonarr failed to delete.
	StatusFailed DeletionStatus = "failed"
)

// Active tells whether the deletion is still to happen, or happening.
func (s DeletionStatus) Active() bool {
	return s == StatusQueued || s == StatusDeleting
}

// Deletion is an item the owner chose to delete, or an empty series to
// remove from Sonarr, in the queue of deletions.
type Deletion struct {
	ID    int64
	Key   Key
	Kind  Kind
	Title string
	// Size is what deleting it frees, as last seen.
	Size   int64
	Status DeletionStatus
	// Requeues counts the times it went to the end of the queue, after
	// failing for a passing reason.
	Requeues int
	// Begun is true once an attempt started changing Radarr or Sonarr: a
	// later one finishes it, even if the item no longer looks like a
	// suggestion, as a season whose deleted episodes Plex forgot the plays
	// of.
	Begun bool
	// Error tells why it was skipped, or failed, or queued again.
	Error      string
	QueuedAt   time.Time
	StartedAt  time.Time
	FinishedAt time.Time
}

// ActionKind is what an action did. The strings are stored: they must not
// change.
type ActionKind string

const (
	Unmonitored ActionKind = "unmonitor"
	Deleted     ActionKind = "delete"
)

// Cursor tells how far the plays of Plex's history were handled. It is
// stored as JSON: its field names must not change.
type Cursor struct {
	// HistoryID is the ID of the last entry handled. Plex numbers them in
	// the order it adds them.
	HistoryID int64 `json:"historyId"`
	// At is when the latest play handled was made.
	At time.Time `json:"at"`
}

// Notification tells when suggestions were last notified, and which. It is
// stored as JSON: its field names must not change.
type Notification struct {
	SentAt time.Time `json:"sentAt"`
	Keys   []Key     `json:"keys"`
}

// Action is something Arrumarr did in Radarr or Sonarr.
type Action struct {
	ID    int64
	Kind  ActionKind
	Key   Key
	Title string
	// Member is who played what was unmonitored.
	Member string
	// Size is what a deletion freed.
	Size int64
	At   time.Time
}
