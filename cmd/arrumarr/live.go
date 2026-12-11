package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"

	"github.com/rrvieira/arrumarr/internal/cleaner"
	"github.com/rrvieira/arrumarr/internal/household"
	"github.com/rrvieira/arrumarr/internal/plex"
	"github.com/rrvieira/arrumarr/internal/servarr"
	"github.com/rrvieira/arrumarr/internal/server"
	"github.com/rrvieira/arrumarr/internal/settings"
	"github.com/rrvieira/arrumarr/internal/store"
	"github.com/rrvieira/arrumarr/internal/telegram"
	"github.com/rrvieira/arrumarr/internal/watcher"
)

// live keeps the settings, and gives the watcher and the cleaner the
// clients they configure whenever they change. Clients are never changed:
// new ones replace them.
type live struct {
	store     *store.Store
	household *household.Household
	watcher   *watcher.Watcher
	cleaner   *cleaner.Cleaner
	http      *http.Client
	logger    *slog.Logger
	// clientID identifies this Arrumarr to Plex.
	clientID string

	// mu serializes the changes of the settings.
	mu       sync.Mutex
	settings settings.Settings
	// signIns holds the IDs of the plex.tv PINs this Arrumarr asked for and
	// that didn't sign in yet: only those are checked, and the token of
	// each is handed out once.
	signIns map[int64]bool
}

// load puts the saved settings into effect. On the first start there are
// none: the defaults are saved.
func (l *live) load(ctx context.Context) error {
	clientID, err := l.store.PlexClientID(ctx)
	if err != nil {
		return err
	}
	l.clientID = clientID
	saved, found, err := l.store.Settings(ctx)
	if err != nil {
		return err
	}
	if !found {
		saved = settings.Defaults()
		if err := l.store.SaveSettings(ctx, saved); err != nil {
			return err
		}
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	l.settings = saved
	if err := l.apply(saved); err != nil {
		problems, _ := settings.AsProblems(err)
		l.logger.Warn("the settings are incomplete: finish them on the web page to start",
			"fields", strings.Join(slices.Sorted(maps.Keys(problems)), ","))
	}
	return nil
}

// apply gives the watcher and the cleaner what s configures, unless s
// cannot be used. l.mu must be held.
func (l *live) apply(s settings.Settings) error {
	cfg, err := s.Config()
	if err != nil {
		return err
	}
	cfg.Plex.ClientID = l.clientID
	px := plex.New(cfg.Plex, l.http)
	radarr := servarr.NewRadarr(cfg.Radarr, l.http)
	sonarr := servarr.NewSonarr(cfg.Sonarr, l.http)
	// Interfaces left nil, rather than holding a nil *telegram.Client, when
	// nothing is to be told.
	var (
		failures    watcher.Notifier
		suggestions cleaner.Notifier
	)
	if t := cfg.Telegram; t != nil {
		bot := telegram.New(t.Token, t.ChatID, t.TopicID, t.PageURL, l.http)
		failures, suggestions = bot, bot
	}

	l.household.SetSource(px)
	l.watcher.Configure(watcher.Config{
		Plex:      px,
		Radarr:    radarr,
		Sonarr:    sonarr,
		Members:   l.household,
		Notifier:  failures,
		Interval:  cfg.WatchInterval,
		WarnAfter: cfg.WarnAfter,
	})
	l.cleaner.Configure(cleaner.Config{
		Plex:           px,
		Radarr:         radarr,
		Sonarr:         sonarr,
		Members:        l.household,
		Notifier:       suggestions,
		Rules:          cfg.Rules,
		NotifyInterval: cfg.NotifyInterval,
		LowSpace:       cfg.LowSpace,
	})
	return nil
}

// Settings returns the current settings.
func (l *live) Settings() settings.Settings {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.settings
}

// UpdateSettings saves the settings changed to next, and puts them into
// effect.
func (l *live) UpdateSettings(ctx context.Context, next settings.Settings) (settings.Settings, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	updated, err := l.settings.Update(next)
	if err != nil {
		return settings.Settings{}, err
	}
	if err := l.store.SaveSettings(ctx, updated); err != nil {
		return settings.Settings{}, err
	}
	l.settings = updated
	if err := l.apply(updated); err != nil {
		// Update checked them already.
		return settings.Settings{}, err
	}
	l.logger.Info("settings changed")
	return updated, nil
}

// TestPlex reaches the Plex server at p, and asks plex.tv for the members of
// the household.
func (l *live) TestPlex(ctx context.Context, p settings.Plex) (server.PlexServer, error) {
	cfg, err := l.Settings().PlexConnection(p)
	if err != nil {
		return server.PlexServer{}, err
	}
	cfg.ClientID = l.clientID
	px := plex.New(cfg, l.http)
	srv, err := px.Server(ctx)
	if err != nil {
		return server.PlexServer{}, err
	}
	// Only the owner's account reads the plays of every account.
	account, err := px.Account(ctx)
	if err != nil {
		return server.PlexServer{}, err
	}
	if !account.Owns(srv) {
		return server.PlexServer{}, fmt.Errorf("the token is %s's, not the account that owns %s", account.Name, srv.Name)
	}
	members, err := px.Household(ctx)
	if err != nil {
		return server.PlexServer{}, err
	}
	return server.PlexServer{Name: srv.Name, Version: srv.Version, Members: members}, nil
}

// StartPlexSignIn asks plex.tv for a PIN, for the owner to let Arrumarr
// sign in with at the URL returned.
func (l *live) StartPlexSignIn(ctx context.Context) (server.PlexSignIn, error) {
	px := plex.New(plex.Config{ClientID: l.clientID}, l.http)
	pin, err := px.NewPin(ctx)
	if err != nil {
		return server.PlexSignIn{}, err
	}
	l.mu.Lock()
	if l.signIns == nil {
		l.signIns = map[int64]bool{}
	}
	l.signIns[pin.ID] = true
	l.mu.Unlock()
	return server.PlexSignIn{ID: pin.ID, URL: px.AuthURL(pin.Code), ExpiresAt: pin.ExpiresAt}, nil
}

// CheckPlexSignIn tells whether the owner let the PIN with the given ID sign
// in, and returns its token, and the account's name, once they did. It
// returns plex.ErrPinExpired for a PIN this Arrumarr isn't waiting for.
func (l *live) CheckPlexSignIn(ctx context.Context, id int64) (server.PlexAccount, bool, error) {
	l.mu.Lock()
	waiting := l.signIns[id]
	l.mu.Unlock()
	if !waiting {
		return server.PlexAccount{}, false, plex.ErrPinExpired
	}
	px := plex.New(plex.Config{ClientID: l.clientID}, l.http)
	pin, err := px.CheckPin(ctx, id)
	if errors.Is(err, plex.ErrPinExpired) {
		l.forgetSignIn(id)
	}
	if err != nil || pin.Token == "" {
		return server.PlexAccount{}, false, err
	}
	l.forgetSignIn(id)
	account, err := plex.New(plex.Config{Token: pin.Token, ClientID: l.clientID}, l.http).Account(ctx)
	if err != nil {
		return server.PlexAccount{}, false, err
	}
	l.logger.Info("signed in to plex.tv", "account", account.Name)
	return server.PlexAccount{Token: pin.Token, Name: account.Name}, true, nil
}

func (l *live) forgetSignIn(id int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.signIns, id)
}

// TestService reaches Radarr or Sonarr at svc, and returns its version.
func (l *live) TestService(ctx context.Context, field string, svc settings.Service) (string, error) {
	cfg, err := l.Settings().ServiceConnection(field, svc)
	if err != nil {
		return "", err
	}
	if field == "sonarr" {
		return servarr.NewSonarr(cfg, l.http).Version(ctx)
	}
	return servarr.NewRadarr(cfg, l.http).Version(ctx)
}

// TestTelegram sends a test message as t says, with the saved bot token
// when t has none.
func (l *live) TestTelegram(ctx context.Context, t settings.Telegram) error {
	if strings.TrimSpace(t.Token) == "" {
		t.Token = l.Settings().Telegram.Token
	}
	tc, err := t.Config()
	if err != nil {
		return err
	}
	if tc == nil {
		return settings.Problems{"telegram.token": "Required", "telegram.chatId": "Required"}
	}
	return telegram.New(tc.Token, tc.ChatID, tc.TopicID, tc.PageURL, l.http).SendTest(ctx)
}
