package main

import (
	"context"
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

	// mu serializes the changes of the settings.
	mu       sync.Mutex
	settings settings.Settings
}

// load puts the saved settings into effect. On the first start there are
// none: the defaults are saved.
func (l *live) load(ctx context.Context) error {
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
	px := plex.New(cfg, l.http)
	srv, err := px.Server(ctx)
	if err != nil {
		return server.PlexServer{}, err
	}
	members, err := px.Household(ctx)
	if err != nil {
		return server.PlexServer{}, err
	}
	return server.PlexServer{Name: srv.Name, Version: srv.Version, Members: members}, nil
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
