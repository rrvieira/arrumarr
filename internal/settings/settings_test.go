package settings

import (
	"maps"
	"slices"
	"testing"
	"time"
)

func complete() Settings {
	s := Defaults()
	s.Plex = Plex{URL: "http://192.168.1.2:32400/", Token: " plex-token "}
	s.Radarr = Service{URL: "http://radarr:7878", APIKey: "radarr-key"}
	s.Sonarr = Service{URL: "http://sonarr:8989", APIKey: "sonarr-key"}
	return s
}

func problemFields(err error) []string {
	p, _ := AsProblems(err)
	return slices.Sorted(maps.Keys(p))
}

func TestConfig(t *testing.T) {
	if got := problemFields(func() error { _, err := Defaults().Config(); return err }()); !slices.Equal(got, []string{
		"plex.token", "plex.url", "radarr.apiKey", "radarr.url", "sonarr.apiKey", "sonarr.url",
	}) {
		t.Errorf("problems of the defaults = %v, want the connections", got)
	}

	cfg, err := complete().Config()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Plex.URL != "http://192.168.1.2:32400" || cfg.Plex.Token != "plex-token" {
		t.Errorf("plex = %+v, want it normalized", cfg.Plex)
	}
	if cfg.Telegram != nil {
		t.Errorf("telegram = %+v, want none", cfg.Telegram)
	}
	if cfg.WatchInterval != time.Hour || cfg.Rules.Idle != 90*day || cfg.Rules.Postpone != 90*day || cfg.NotifyInterval != 30*day || cfg.WarnAfter != day {
		t.Errorf("periods = %+v", cfg)
	}
	if cfg.LowSpace != 1e12 {
		t.Errorf("low space = %d, want 1 TB", cfg.LowSpace)
	}

	s := complete()
	s.Telegram = Telegram{Token: "t", ChatID: "-100123", TopicID: "7", PageURL: "http://nas:7880/"}
	s.Rules.IdleDays = 0
	s.Rules.WarnAfterDays = 31
	s.Rules.WatchIntervalMinutes = 1441
	s.Rules.LowSpaceTB = -1
	if got := problemFields(func() error { _, err := s.Config(); return err }()); !slices.Equal(got, []string{"rules.idleDays", "rules.lowSpaceTB", "rules.warnAfterDays", "rules.watchIntervalMinutes"}) {
		t.Errorf("problems = %v", got)
	}
	s.Rules = Defaults().Rules
	s.Rules.LowSpaceTB = 0
	if cfg, err := s.Config(); err != nil || cfg.LowSpace != 0 {
		t.Errorf("low space off = %d, %v; want 0", cfg.LowSpace, err)
	}
	s.Rules = Defaults().Rules
	cfg, err = s.Config()
	if err != nil {
		t.Fatal(err)
	}
	if *cfg.Telegram != (TelegramConfig{Token: "t", ChatID: -100123, TopicID: 7, PageURL: "http://nas:7880"}) {
		t.Errorf("telegram = %+v", cfg.Telegram)
	}

	s.Telegram = Telegram{ChatID: "chat"}
	if got := problemFields(func() error { _, err := s.Config(); return err }()); !slices.Equal(got, []string{"telegram.chatId", "telegram.token"}) {
		t.Errorf("problems = %v", got)
	}
}

func TestUpdate(t *testing.T) {
	cur := complete()
	cur.Telegram = Telegram{Token: "bot", ChatID: "1"}

	// Credentials left empty are kept.
	next, _ := cur.Redacted()
	next.Rules.IdleDays = 120
	got, err := cur.Update(next)
	if err != nil {
		t.Fatal(err)
	}
	if got.Plex.Token != "plex-token" || got.Radarr.APIKey != "radarr-key" || got.Sonarr.APIKey != "sonarr-key" || got.Telegram.Token != "bot" || got.Rules.IdleDays != 120 {
		t.Errorf("updated = %+v", got)
	}

	// Not when their address changed.
	next.Plex.URL = "http://elsewhere:32400"
	next.Radarr.URL = "http://elsewhere:7878"
	if _, err := cur.Update(next); !slices.Equal(problemFields(err), []string{"plex.token", "radarr.apiKey"}) {
		t.Errorf("update to other addresses = %v, want the secrets asked for again", err)
	}
	next.Plex.Token, next.Radarr.APIKey = "new", "new"
	if got, err := cur.Update(next); err != nil || got.Plex.Token != "new" {
		t.Errorf("update with new secrets = %+v, %v", got, err)
	}

	// No chat turns the notifications off, token and all.
	next, _ = cur.Redacted()
	next.Telegram = Telegram{}
	if got, err := cur.Update(next); err != nil || got.Telegram.Token != "" {
		t.Errorf("turning Telegram off = %+v, %v", got.Telegram, err)
	}
}

func TestConnections(t *testing.T) {
	cur := complete()
	if cfg, err := cur.PlexConnection(Plex{URL: "http://192.168.1.2:32400"}); err != nil || cfg.Token != "plex-token" {
		t.Errorf("plex connection = %+v, %v, want the saved token", cfg, err)
	}
	if _, err := cur.PlexConnection(Plex{URL: "http://elsewhere:32400"}); !slices.Equal(problemFields(err), []string{"plex.token"}) {
		t.Errorf("plex connection elsewhere = %v, want the token asked for", err)
	}
	if cfg, err := cur.ServiceConnection("sonarr", Service{URL: "http://sonarr:8989/"}); err != nil || cfg.APIKey != "sonarr-key" {
		t.Errorf("sonarr connection = %+v, %v, want the saved key", cfg, err)
	}
	if _, err := Defaults().ServiceConnection("radarr", Service{URL: "nope"}); !slices.Equal(problemFields(err), []string{"radarr.apiKey", "radarr.url"}) {
		t.Errorf("radarr connection = %v", err)
	}
}

func TestRedacted(t *testing.T) {
	s := complete()
	r, set := s.Redacted()
	if r.Plex.Token != "" || r.Radarr.APIKey != "" || r.Sonarr.APIKey != "" || s.Plex.Token == "" {
		t.Errorf("redacted = %+v, original = %+v", r, s)
	}
	if !set["plex.token"] || !set["radarr.apiKey"] || set["telegram.token"] {
		t.Errorf("set = %v", set)
	}
}
