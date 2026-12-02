// Package household tells who lives in the house: the users of the Plex Home
// of the server's owner, whose plays are the only ones that count. They are
// asked for at most hourly, and the last list obtained stands in when they
// can't be.
package household

import (
	"context"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/rrvieira/arrumarr/internal/library"
)

// maxAge is how long the members obtained are used before asking again.
const maxAge = time.Hour

// Source tells who lives in the house: plex.tv.
type Source interface {
	Household(ctx context.Context) ([]library.Member, error)
}

// Store keeps the last list of members obtained.
type Store interface {
	// Members reports false when no list was ever saved.
	Members(ctx context.Context) ([]library.Member, bool, error)
	SaveMembers(ctx context.Context, members []library.Member) error
}

// Household keeps the members of the household. Its exported fields must
// be set before use, and not changed afterwards.
type Household struct {
	Store  Store
	Logger *slog.Logger

	// now returns the current time, which is time.Now when nil.
	now func() time.Time

	mu        sync.Mutex
	source    Source
	members   []library.Member
	fetchedAt time.Time
}

// SetSource sets where the members are asked for from now on, and forgets
// when they were last, so that the next call asks.
func (h *Household) SetSource(src Source) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.source = src
	h.fetchedAt = time.Time{}
}

// Members returns the members of the household: as asked for in the last
// hour, or else as the source tells now. When it can't, the last list
// obtained stands in, as long as there is one.
func (h *Household) Members(ctx context.Context) ([]library.Member, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.members != nil && h.clock().Sub(h.fetchedAt) < maxAge {
		return h.members, nil
	}
	if h.source == nil {
		return h.last(ctx, nil)
	}
	members, err := h.source.Household(ctx)
	if err != nil {
		return h.last(ctx, err)
	}
	if !slices.Equal(members, h.members) {
		if err := h.Store.SaveMembers(ctx, members); err != nil {
			return nil, err
		}
		h.Logger.Info("household members", "members", names(members))
	}
	h.members, h.fetchedAt = members, h.clock()
	return members, nil
}

// Last returns the members obtained last, without asking, or nil if none
// were yet.
func (h *Household) Last() []library.Member {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.members
}

// last returns the last members obtained, since fetching them failed with
// err, or returns err when there are none. h.mu must be held.
func (h *Household) last(ctx context.Context, err error) ([]library.Member, error) {
	if h.members == nil {
		saved, found, loadErr := h.Store.Members(ctx)
		if loadErr != nil {
			return nil, loadErr
		}
		if !found {
			return nil, err
		}
		h.members = saved
	}
	if err != nil {
		h.Logger.Warn("can't ask plex.tv for the household members: the last ones obtained stand in", "error", err)
		// Asked again in a while rather than at every play.
		h.fetchedAt = h.clock().Add(-maxAge + 5*time.Minute)
	}
	return h.members, nil
}

func (h *Household) clock() time.Time {
	if h.now != nil {
		return h.now()
	}
	return time.Now()
}

func names(members []library.Member) []string {
	n := make([]string, len(members))
	for i, m := range members {
		n[i] = m.Name
	}
	return n
}
