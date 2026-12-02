package household

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/rrvieira/arrumarr/internal/library"
	"github.com/rrvieira/arrumarr/internal/store"
)

type fakeSource struct {
	members []library.Member
	err     error
	asked   int
}

func (f *fakeSource) Household(context.Context) ([]library.Member, error) {
	f.asked++
	return f.members, f.err
}

func TestMembers(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "arrumarr.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	newHousehold := func() *Household {
		return &Household{Store: db, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), now: func() time.Time { return now }}
	}
	both := []library.Member{{AccountID: 1, Name: "owner"}, {AccountID: 2, Name: "partner"}}

	h := newHousehold()
	src := &fakeSource{err: errors.New("plex.tv is down")}
	h.SetSource(src)
	if _, err := h.Members(ctx); err == nil {
		t.Error("members with plex.tv down and none saved: want an error")
	}

	src.err, src.members = nil, both
	if got, err := h.Members(ctx); err != nil || !reflect.DeepEqual(got, both) {
		t.Errorf("members = %v, %v", got, err)
	}
	now = now.Add(30 * time.Minute)
	h.Members(ctx)
	if src.asked != 2 {
		t.Errorf("asked plex.tv %d times, want not again within the hour", src.asked)
	}

	// Another start, with plex.tv down: the members saved stand in.
	h = newHousehold()
	src = &fakeSource{err: errors.New("plex.tv is down")}
	h.SetSource(src)
	if got, err := h.Members(ctx); err != nil || !reflect.DeepEqual(got, both) {
		t.Errorf("members with plex.tv down = %v, %v, want the last ones obtained", got, err)
	}
	h.Members(ctx)
	if src.asked != 1 {
		t.Errorf("asked plex.tv %d times, want not again at once", src.asked)
	}
	now = now.Add(6 * time.Minute)
	src.err, src.members = nil, both[:1]
	if got, _ := h.Members(ctx); !reflect.DeepEqual(got, both[:1]) {
		t.Errorf("members = %v, want those plex.tv tells again", got)
	}
	if saved, _, _ := db.Members(ctx); !reflect.DeepEqual(saved, both[:1]) {
		t.Errorf("saved = %v", saved)
	}
}
