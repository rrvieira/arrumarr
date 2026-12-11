// Package settings holds what Arrumarr is set up with on its web page: how
// to reach Plex, Radarr, Sonarr and Telegram, and the periods and limits of
// its rules.
// They are saved in the database, and can change while Arrumarr runs.
package settings

import (
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/rrvieira/arrumarr/internal/library"
	"github.com/rrvieira/arrumarr/internal/plex"
	"github.com/rrvieira/arrumarr/internal/servarr"
)

const (
	day = 24 * time.Hour
	// terabyte is the unit of the free space setting, in powers of 1000
	// like every size Arrumarr tells.
	terabyte = 1_000_000_000_000
)

// Settings are the settings as saved and edited. They are stored as JSON:
// their field names must not change.
type Settings struct {
	Plex     Plex     `json:"plex"`
	Radarr   Service  `json:"radarr"`
	Sonarr   Service  `json:"sonarr"`
	Telegram Telegram `json:"telegram"`
	Rules    Rules    `json:"rules"`
}

// Plex tells how to reach the Plex Media Server.
type Plex struct {
	URL string `json:"url"`
	// Token is the token of the server owner's account.
	Token string `json:"token"`
}

// Service tells how to reach Radarr or Sonarr.
type Service struct {
	URL    string `json:"url"`
	APIKey string `json:"apiKey"`
}

// Telegram tells where the notifications go. They go nowhere while the
// token and the chat are both empty.
type Telegram struct {
	// Token is the token of the bot that sends them, and ChatID the numeric
	// ID of the chat they are sent to.
	Token  string `json:"token"`
	ChatID string `json:"chatId"`
	// TopicID is the numeric ID of the topic of the chat, if it is a group
	// with topics and they go to one.
	TopicID string `json:"topicId"`
	// PageURL is the address of the web page they link to, as reached from
	// where they are read. Without it, they link nowhere.
	PageURL string `json:"pageUrl"`
}

// Rules are the periods and limits of the rules.
type Rules struct {
	// WatchIntervalMinutes is how often Plex's history is read, to unmonitor
	// what was watched.
	WatchIntervalMinutes int `json:"watchIntervalMinutes"`
	// IdleDays is how long an item must go without plays to be suggested.
	IdleDays int `json:"idleDays"`
	// PostponeDays is how long a postponed item stays off the list.
	PostponeDays int `json:"postponeDays"`
	// NotifyIntervalDays is the least time between two notifications of
	// suggestions.
	NotifyIntervalDays int `json:"notifyIntervalDays"`
	// WarnAfterDays is how long unmonitoring fails before the owner is
	// warned.
	WarnAfterDays int `json:"warnAfterDays"`
	// LowSpaceTB is the free space, in TB, below which a disk of the
	// library is low: the page shows it, and the owner is warned. 0 for
	// never.
	LowSpaceTB int `json:"lowSpaceTB"`
}

// The bounds of the periods and limits, in their unit.
var bounds = map[string][2]int{
	"watchIntervalMinutes": {1, 1440},
	"idleDays":             {1, 3650},
	"postponeDays":         {1, 3650},
	"notifyIntervalDays":   {1, 365},
	"warnAfterDays":        {1, 30},
	"lowSpaceTB":           {0, 1000},
}

// Defaults returns the settings Arrumarr starts with. The connections have
// no default.
func Defaults() Settings {
	return Settings{Rules: Rules{WatchIntervalMinutes: 60, IdleDays: 90, PostponeDays: 90, NotifyIntervalDays: 30, WarnAfterDays: 1, LowSpaceTB: 1}}
}

// Config is what valid settings configure.
type Config struct {
	Plex   plex.Config
	Radarr servarr.Config
	Sonarr servarr.Config
	// Telegram is nil when the notifications go nowhere.
	Telegram *TelegramConfig
	Rules    library.Rules
	// WatchInterval is how often Plex's history is read.
	WatchInterval  time.Duration
	NotifyInterval time.Duration
	WarnAfter      time.Duration
	// LowSpace is the free space, in bytes, below which a disk is low, 0
	// for never.
	LowSpace int64
}

// TelegramConfig is where the notifications go.
type TelegramConfig struct {
	Token  string
	ChatID int64
	// TopicID is 0 for none.
	TopicID int64
	PageURL string
}

// Config returns what s configures, or Problems telling what is missing or
// invalid in it.
func (s Settings) Config() (Config, error) {
	s = s.Normalized()
	c := checker{problems: Problems{}}
	cfg := Config{
		Plex:   plex.Config{URL: c.url("plex.url", s.Plex.URL), Token: c.required("plex.token", s.Plex.Token)},
		Radarr: c.service("radarr", s.Radarr),
		Sonarr: c.service("sonarr", s.Sonarr),
		Rules: library.Rules{
			Idle:     c.period("rules.idleDays", s.Rules.IdleDays, day),
			Postpone: c.period("rules.postponeDays", s.Rules.PostponeDays, day),
		},
		WatchInterval:  c.period("rules.watchIntervalMinutes", s.Rules.WatchIntervalMinutes, time.Minute),
		NotifyInterval: c.period("rules.notifyIntervalDays", s.Rules.NotifyIntervalDays, day),
		WarnAfter:      c.period("rules.warnAfterDays", s.Rules.WarnAfterDays, day),
		LowSpace:       int64(c.bounded("rules.lowSpaceTB", s.Rules.LowSpaceTB, "TB")) * terabyte,
	}
	cfg.Telegram = c.telegram(s.Telegram)
	if len(c.problems) > 0 {
		return Config{}, c.problems
	}
	return cfg, nil
}

// Config returns where t says the notifications go, nil for nowhere, or
// Problems telling what is missing or invalid in it.
func (t Telegram) Config() (*TelegramConfig, error) {
	c := checker{problems: Problems{}}
	cfg := c.telegram(Settings{Telegram: t}.Normalized().Telegram)
	if len(c.problems) > 0 {
		return nil, c.problems
	}
	return cfg, nil
}

// Update returns next, as it replaces s. The Plex token and the API keys left
// empty in next are kept from s, unless their address changed: since the web
// page has no authentication, anyone who can reach it could otherwise have
// them sent elsewhere. The bot token left empty is kept unless next has no
// chat either, which turns the notifications off. It returns Problems when
// next cannot be used, in which case nothing must change.
func (s Settings) Update(next Settings) (Settings, error) {
	cur, next := s.Normalized(), next.Normalized()
	problems := Problems{}
	var ok bool
	if next.Plex.Token, ok = keep(cur.Plex.URL, cur.Plex.Token, next.Plex.URL, next.Plex.Token); !ok {
		problems.add("plex.token", "Enter the token again, since the address changed")
	}
	if next.Radarr.APIKey, ok = keep(cur.Radarr.URL, cur.Radarr.APIKey, next.Radarr.URL, next.Radarr.APIKey); !ok {
		problems.add("radarr.apiKey", "Enter the API key again, since the address changed")
	}
	if next.Sonarr.APIKey, ok = keep(cur.Sonarr.URL, cur.Sonarr.APIKey, next.Sonarr.URL, next.Sonarr.APIKey); !ok {
		problems.add("sonarr.apiKey", "Enter the API key again, since the address changed")
	}
	if next.Telegram.Token == "" && next.Telegram.ChatID != "" {
		next.Telegram.Token = cur.Telegram.Token
	}
	if _, err := next.Config(); err != nil {
		if invalid, ok := AsProblems(err); ok {
			for field, msg := range invalid {
				problems.add(field, msg)
			}
		}
	}
	if len(problems) > 0 {
		return Settings{}, problems
	}
	return next, nil
}

// PlexConnection returns how to reach the Plex server at p, before s is
// changed to it: a token left empty is that of s, as Update keeps it. It
// returns Problems when p cannot be used.
func (s Settings) PlexConnection(p Plex) (plex.Config, error) {
	cur := s.Normalized().Plex
	p = Settings{Plex: p}.Normalized().Plex
	c := checker{problems: Problems{}}
	token, ok := keep(cur.URL, cur.Token, p.URL, p.Token)
	if !ok {
		c.problems.add("plex.token", "Enter the token again, since the address changed")
	}
	cfg := plex.Config{URL: c.url("plex.url", p.URL), Token: c.required("plex.token", token)}
	if len(c.problems) > 0 {
		return plex.Config{}, c.problems
	}
	return cfg, nil
}

// ServiceConnection returns how to reach Radarr or Sonarr, as field says,
// at svc, before s is changed to it: an API key left empty is that of s, as
// Update keeps it. It returns Problems when svc cannot be used.
func (s Settings) ServiceConnection(field string, svc Service) (servarr.Config, error) {
	n := s.Normalized()
	cur := n.Radarr
	if field == "sonarr" {
		cur = n.Sonarr
	}
	svc = svc.normalized()
	c := checker{problems: Problems{}}
	key, ok := keep(cur.URL, cur.APIKey, svc.URL, svc.APIKey)
	if !ok {
		c.problems.add(field+".apiKey", "Enter the API key again, since the address changed")
	}
	cfg := servarr.Config{URL: c.url(field+".url", svc.URL), APIKey: c.required(field+".apiKey", key)}
	if len(c.problems) > 0 {
		return servarr.Config{}, c.problems
	}
	return cfg, nil
}

// keep returns the secret to use with nextURL: nextSecret, or else the
// current one while the address stays the same. It reports false when the
// address changed, with no secret given, while there was one: it must be
// given again.
func keep(curURL, curSecret, nextURL, nextSecret string) (string, bool) {
	switch {
	case nextSecret != "":
		return nextSecret, true
	case nextURL != curURL:
		return "", curSecret == ""
	default:
		return curSecret, true
	}
}

// Redacted returns a copy of s without its credentials, which never leave
// Arrumarr, and tells which of them are set, by field.
func (s Settings) Redacted() (Settings, map[string]bool) {
	set := map[string]bool{}
	for field, v := range s.secrets() {
		set[field] = *v != ""
		*v = ""
	}
	return s, set
}

// secrets returns the fields of s holding credentials, by name.
func (s *Settings) secrets() map[string]*string {
	return map[string]*string{
		"plex.token":     &s.Plex.Token,
		"radarr.apiKey":  &s.Radarr.APIKey,
		"sonarr.apiKey":  &s.Sonarr.APIKey,
		"telegram.token": &s.Telegram.Token,
	}
}

// Normalized returns s with surrounding spaces trimmed, and addresses
// without a trailing slash.
func (s Settings) Normalized() Settings {
	s.Plex.URL = trimURL(s.Plex.URL)
	s.Plex.Token = strings.TrimSpace(s.Plex.Token)
	s.Radarr = s.Radarr.normalized()
	s.Sonarr = s.Sonarr.normalized()
	s.Telegram.Token = strings.TrimSpace(s.Telegram.Token)
	s.Telegram.ChatID = strings.TrimSpace(s.Telegram.ChatID)
	s.Telegram.TopicID = strings.TrimSpace(s.Telegram.TopicID)
	s.Telegram.PageURL = trimURL(s.Telegram.PageURL)
	return s
}

func (svc Service) normalized() Service {
	svc.URL = trimURL(svc.URL)
	svc.APIKey = strings.TrimSpace(svc.APIKey)
	return svc
}

func trimURL(u string) string {
	return strings.TrimRight(strings.TrimSpace(u), "/")
}

// Problems tells what is missing or invalid in settings, by field. Fields are
// named by their JSON path, e.g. "radarr.url", and the messages are shown on
// the web page as they are.
type Problems map[string]string

func (p Problems) Error() string {
	var b strings.Builder
	b.WriteString("invalid settings")
	for i, field := range slices.Sorted(maps.Keys(p)) {
		sep := "; "
		if i == 0 {
			sep = ": "
		}
		fmt.Fprintf(&b, "%s%s: %s", sep, field, p[field])
	}
	return b.String()
}

// add records a problem of field, unless it has one already.
func (p Problems) add(field, msg string) {
	if _, ok := p[field]; !ok {
		p[field] = msg
	}
}

// AsProblems returns the Problems err holds, if any.
func AsProblems(err error) (Problems, bool) {
	return errors.AsType[Problems](err)
}

// checker checks values and collects what is wrong with them.
type checker struct {
	problems Problems
}

func (c *checker) required(field, v string) string {
	if v == "" {
		c.problems.add(field, "Required")
	}
	return v
}

func (c *checker) url(field, v string) string {
	if c.required(field, v) == "" {
		return ""
	}
	return c.optionalURL(field, v)
}

func (c *checker) optionalURL(field, v string) string {
	if v == "" {
		return ""
	}
	if u, err := url.Parse(v); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		c.problems.add(field, "Enter an address starting with http:// or https://")
	}
	return v
}

func (c *checker) service(field string, svc Service) servarr.Config {
	return servarr.Config{URL: c.url(field+".url", svc.URL), APIKey: c.required(field+".apiKey", svc.APIKey)}
}

// telegram checks t, which sends nothing while its token and chat are both
// empty.
func (c *checker) telegram(t Telegram) *TelegramConfig {
	if t.Token == "" && t.ChatID == "" {
		c.optionalURL("telegram.pageUrl", t.PageURL)
		if t.TopicID != "" {
			c.problems.add("telegram.chatId", "Required with a topic")
		}
		return nil
	}
	return &TelegramConfig{
		Token:   c.required("telegram.token", t.Token),
		ChatID:  c.chatID("telegram.chatId", t.ChatID),
		TopicID: c.topicID("telegram.topicId", t.TopicID),
		PageURL: c.optionalURL("telegram.pageUrl", t.PageURL),
	}
}

// period checks n, in unit, against its bounds.
func (c *checker) period(field string, n int, unit time.Duration) time.Duration {
	name := "days"
	if unit == time.Minute {
		name = "minutes"
	}
	return time.Duration(c.bounded(field, n, name)) * unit
}

// bounded checks n, in the unit named, against its bounds.
func (c *checker) bounded(field string, n int, unit string) int {
	b := bounds[strings.TrimPrefix(field, "rules.")]
	if n < b[0] || n > b[1] {
		c.problems.add(field, fmt.Sprintf("Enter from %d to %d %s", b[0], b[1], unit))
	}
	return n
}

func (c *checker) chatID(field, v string) int64 {
	if c.required(field, v) == "" {
		return 0
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		c.problems.add(field, "Enter the numeric ID of the chat, like 123456789 or -1001234567890 for a group")
	}
	return n
}

func (c *checker) topicID(field, v string) int64 {
	if v == "" {
		return 0
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n <= 0 {
		c.problems.add(field, "Enter the numeric ID of the topic, or leave it empty")
	}
	return n
}
