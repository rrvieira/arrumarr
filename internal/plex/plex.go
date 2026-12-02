// Package plex reads a Plex Media Server: what was played on it, what it
// holds and what it plays. It also asks plex.tv who lives in the Plex Home
// of the server's owner.
package plex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/rrvieira/arrumarr/internal/httpjson"
	"github.com/rrvieira/arrumarr/internal/library"
)

const (
	plexTV = "https://plex.tv"
	// pageSize is how many entries a request lists at most.
	pageSize = 500
	// product names Arrumarr to Plex, as in plex.tv's list of the devices
	// signed in.
	product = "Arrumarr"
	// authURL is the page of plex.tv where the owner lets a PIN sign in.
	authURL = "https://app.plex.tv/auth"
)

// Config tells how to reach the server: its address, and the token of its
// owner's account, which plex.tv also takes.
type Config struct {
	URL   string
	Token string
	// ClientID identifies this Arrumarr to Plex, which ties the tokens it
	// signs in for to it. Each installation needs its own, kept.
	ClientID string
}

// Client reads a Plex Media Server, as its owner.
type Client struct {
	baseURL  string
	token    string
	clientID string
	http     *http.Client
	tvURL    string
	pageSize int
}

// New returns a Client of the server cfg tells, which sends its requests
// through hc.
func New(cfg Config, hc *http.Client) *Client {
	return &Client{
		baseURL:  strings.TrimRight(cfg.URL, "/"),
		token:    cfg.Token,
		clientID: cfg.ClientID,
		http:     hc,
		tvURL:    plexTV,
		pageSize: pageSize,
	}
}

// Server is what a server tells about itself.
type Server struct {
	Name    string
	Version string
	// Owner is the plex.tv user name or email of its owner, "" if it has
	// none.
	Owner string
}

// Server returns what the server tells about itself, which tells that it
// can be reached and takes the token.
func (c *Client) Server(ctx context.Context) (Server, error) {
	var r container[struct {
		FriendlyName   string `json:"friendlyName"`
		Version        string `json:"version"`
		MyPlexUsername string `json:"myPlexUsername"`
	}]
	if err := c.get(ctx, "/", nil, &r); err != nil {
		return Server{}, err
	}
	mc := r.MediaContainer
	return Server{Name: mc.FriendlyName, Version: mc.Version, Owner: mc.MyPlexUsername}, nil
}

// Play is an entry of the server's history: a play that went past the
// watched threshold set in Plex. Marking an item watched by hand adds none.
type Play struct {
	// HistoryID numbers the entries in the order they were added.
	HistoryID int64
	// RatingKey is the item played, or "" once it is gone from the library.
	RatingKey string
	AccountID int64
	At        time.Time
	// Type is "movie", "episode", or another kind of media, like "clip".
	Type string
	// Title names what was played for people, e.g. "Ted Lasso S04E10".
	Title string
}

type historyEntry struct {
	HistoryKey       string `json:"historyKey"`
	RatingKey        string `json:"ratingKey"`
	AccountID        int64  `json:"accountID"`
	ViewedAt         int64  `json:"viewedAt"`
	Type             string `json:"type"`
	Title            string `json:"title"`
	GrandparentTitle string `json:"grandparentTitle"`
	ParentIndex      int    `json:"parentIndex"`
	Index            int    `json:"index"`
}

// History returns the plays of every account played since the given time,
// or ever when it is zero, oldest first.
func (c *Client) History(ctx context.Context, since time.Time) ([]Play, error) {
	q := url.Values{"sort": {"viewedAt:asc"}}
	if !since.IsZero() {
		q.Set("viewedAt>", strconv.FormatInt(since.Unix(), 10))
	}
	entries, err := getAll[historyEntry](ctx, c, "/status/sessions/history/all", q)
	if err != nil {
		return nil, err
	}
	plays := make([]Play, 0, len(entries))
	for _, e := range entries {
		id, err := strconv.ParseInt(e.HistoryKey[strings.LastIndexByte(e.HistoryKey, '/')+1:], 10, 64)
		if err != nil {
			return nil, fmt.Errorf("plex: history: unexpected entry %q", e.HistoryKey)
		}
		p := Play{
			HistoryID: id,
			RatingKey: e.RatingKey,
			AccountID: e.AccountID,
			At:        time.Unix(e.ViewedAt, 0),
			Type:      e.Type,
			Title:     e.Title,
		}
		if e.Type == "episode" {
			p.Title = fmt.Sprintf("%s S%02dE%02d", e.GrandparentTitle, e.ParentIndex, e.Index)
		}
		plays = append(plays, p)
	}
	return plays, nil
}

// Item is a movie or an episode the server holds.
type Item struct {
	RatingKey string
	// Type is "movie" or "episode".
	Type string
	// TMDBID is a movie's TMDB ID, 0 when unknown.
	TMDBID int
	// Files are the paths of its files, as the server sees them.
	Files []string
}

type metadata struct {
	RatingKey string `json:"ratingKey"`
	Type      string `json:"type"`
	GUIDs     guids  `json:"Guid"`
	Media     []struct {
		Parts []struct {
			File string `json:"file"`
		} `json:"Part"`
	} `json:"Media"`
}

// guids are the IDs of an item in other databases, e.g. "tmdb://603".
type guids []struct {
	ID string `json:"id"`
}

// UnmarshalJSON decodes the list of an item's "Guid", and ignores its
// "guid", Plex's own ID, a string, which encoding/json also hands to the
// field, since it matches names regardless of case.
func (g *guids) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '"' {
		return nil
	}
	type plain guids
	return json.Unmarshal(b, (*plain)(g))
}

func (m metadata) item() Item {
	it := Item{RatingKey: m.RatingKey, Type: m.Type}
	for _, g := range m.GUIDs {
		if id, ok := strings.CutPrefix(g.ID, "tmdb://"); ok && m.Type == "movie" {
			it.TMDBID, _ = strconv.Atoi(id)
		}
	}
	for _, media := range m.Media {
		for _, p := range media.Parts {
			if p.File != "" {
				it.Files = append(it.Files, p.File)
			}
		}
	}
	return it
}

// Library returns the movies and the episodes the server holds.
func (c *Client) Library(ctx context.Context) ([]Item, error) {
	var sections container[struct {
		Directories []struct {
			Key  string `json:"key"`
			Type string `json:"type"`
		} `json:"Directory"`
	}]
	if err := c.get(ctx, "/library/sections", nil, &sections); err != nil {
		return nil, err
	}
	var items []Item
	for _, d := range sections.MediaContainer.Directories {
		q := url.Values{"includeGuids": {"1"}}
		switch d.Type {
		case "movie":
		case "show":
			// Type 4 lists the episodes of the shows.
			q.Set("type", "4")
		default:
			continue
		}
		all, err := getAll[metadata](ctx, c, "/library/sections/"+url.PathEscape(d.Key)+"/all", q)
		if err != nil {
			return nil, err
		}
		for _, m := range all {
			items = append(items, m.item())
		}
	}
	return items, nil
}

// Metadata returns the item with the given rating key. It reports false when
// the server has none.
func (c *Client) Metadata(ctx context.Context, ratingKey string) (Item, bool, error) {
	var r container[struct {
		Metadata []metadata `json:"Metadata"`
	}]
	err := c.get(ctx, "/library/metadata/"+url.PathEscape(ratingKey), nil, &r)
	switch {
	case httpjson.IsStatus(err, http.StatusNotFound):
		return Item{}, false, nil
	case err != nil:
		return Item{}, false, err
	case len(r.MediaContainer.Metadata) == 0:
		return Item{}, false, nil
	}
	return r.MediaContainer.Metadata[0].item(), true, nil
}

// Playing returns the rating keys of what is being played, by anyone.
func (c *Client) Playing(ctx context.Context) ([]string, error) {
	var r container[struct {
		Metadata []struct {
			RatingKey string `json:"ratingKey"`
		} `json:"Metadata"`
	}]
	if err := c.get(ctx, "/status/sessions", nil, &r); err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(r.MediaContainer.Metadata))
	for _, m := range r.MediaContainer.Metadata {
		keys = append(keys, m.RatingKey)
	}
	return keys, nil
}

type container[T any] struct {
	MediaContainer T `json:"MediaContainer"`
}

// getAll lists every entry at path, a page at a time.
func getAll[T any](ctx context.Context, c *Client, path string, query url.Values) ([]T, error) {
	var all []T
	for start := 0; ; {
		q := url.Values{}
		maps.Copy(q, query)
		q.Set("X-Plex-Container-Start", strconv.Itoa(start))
		q.Set("X-Plex-Container-Size", strconv.Itoa(c.pageSize))
		var page container[struct {
			TotalSize int `json:"totalSize"`
			Metadata  []T `json:"Metadata"`
		}]
		if err := c.get(ctx, path, q, &page); err != nil {
			return nil, err
		}
		got := page.MediaContainer.Metadata
		all = append(all, got...)
		start += len(got)
		if len(got) < c.pageSize || start >= page.MediaContainer.TotalSize {
			return all, nil
		}
	}
}

// get decodes the JSON the server answers at path. The token goes in a
// header, so that it is never part of a URL that errors may tell.
func (c *Client) get(ctx context.Context, path string, query url.Values, out any) error {
	req, err := httpjson.NewRequest(ctx, http.MethodGet, c.baseURL+path, query, nil)
	if err != nil {
		return fmt.Errorf("plex: GET %s: %w", path, err)
	}
	c.identify(req)
	if err := httpjson.Do(c.http, req, out); err != nil {
		return fmt.Errorf("plex: GET %s: %w", path, err)
	}
	return nil
}

// identify adds to req the token, if any, and who sends it, as every Plex
// client does.
func (c *Client) identify(req *http.Request) {
	if c.token != "" {
		req.Header.Set("X-Plex-Token", c.token)
	}
	req.Header.Set("X-Plex-Client-Identifier", c.clientID)
	req.Header.Set("X-Plex-Product", product)
	req.Header.Set("X-Plex-Device-Name", product)
}

// Household returns the users of the Plex Home of the token's account, the
// server's owner, which plex.tv knows: the owner first, as account 1, which
// is how the server's history names them.
func (c *Client) Household(ctx context.Context) ([]library.Member, error) {
	owner, err := c.account(ctx)
	if err != nil {
		return nil, err
	}
	members := []library.Member{{AccountID: 1, Name: owner.name()}}
	var home struct {
		Users []tvUser `json:"users"`
	}
	err = c.tv(ctx, http.MethodGet, "/api/v2/home/users", nil, &home)
	if httpjson.IsStatus(err, http.StatusNotFound) {
		// Not in a Plex Home: the owner lives alone.
		return members, nil
	}
	if err != nil {
		return nil, err
	}
	for _, u := range home.Users {
		if u.ID != owner.ID {
			members = append(members, library.Member{AccountID: u.ID, Name: u.name()})
		}
	}
	return members, nil
}

type tvUser struct {
	ID       int64  `json:"id"`
	Title    string `json:"title"`
	Username string `json:"username"`
	Email    string `json:"email"`
}

func (u tvUser) name() string {
	if u.Title != "" {
		return u.Title
	}
	if u.Username != "" {
		return u.Username
	}
	return strconv.FormatInt(u.ID, 10)
}

// account returns the account of the token.
func (c *Client) account(ctx context.Context) (tvUser, error) {
	var u tvUser
	err := c.tv(ctx, http.MethodGet, "/api/v2/user", nil, &u)
	return u, err
}

// Account is a plex.tv account.
type Account struct {
	// Name is how Plex shows it.
	Name     string
	Username string
	Email    string
}

// Owns tells whether the account owns srv.
func (a Account) Owns(srv Server) bool {
	return srv.Owner != "" && (strings.EqualFold(srv.Owner, a.Username) || strings.EqualFold(srv.Owner, a.Email))
}

// Account returns the account of the token, as plex.tv tells.
func (c *Client) Account(ctx context.Context) (Account, error) {
	u, err := c.account(ctx)
	if err != nil {
		return Account{}, err
	}
	return Account{Name: u.name(), Username: u.Username, Email: u.Email}, nil
}

func (c *Client) tv(ctx context.Context, method, path string, query url.Values, out any) error {
	req, err := httpjson.NewRequest(ctx, method, c.tvURL+path, query, nil)
	if err != nil {
		return fmt.Errorf("plex.tv: %s %s: %w", method, path, err)
	}
	c.identify(req)
	if err := httpjson.Do(c.http, req, out); err != nil {
		return fmt.Errorf("plex.tv: %s %s: %w", method, path, err)
	}
	return nil
}

// Pin is a request to sign in to plex.tv: once the owner lets it, at its
// AuthURL, it holds a token of their own for Arrumarr, which plex.tv lists
// among their devices, to revoke apart from the others.
type Pin struct {
	ID   int64
	Code string
	// Token is "" until the owner lets the PIN sign in.
	Token     string
	ExpiresAt time.Time
}

// ErrPinExpired is returned for a PIN plex.tv no longer knows.
var ErrPinExpired = errors.New("plex.tv: the sign-in expired: start again")

type pin struct {
	ID        int64     `json:"id"`
	Code      string    `json:"code"`
	AuthToken *string   `json:"authToken"`
	ExpiresAt time.Time `json:"expiresAt"`
}

func (p pin) pin() Pin {
	r := Pin{ID: p.ID, Code: p.Code, ExpiresAt: p.ExpiresAt}
	if p.AuthToken != nil {
		r.Token = *p.AuthToken
	}
	return r
}

// NewPin asks plex.tv for a PIN to sign in with. It needs no token.
func (c *Client) NewPin(ctx context.Context) (Pin, error) {
	var p pin
	if err := c.tv(ctx, http.MethodPost, "/api/v2/pins", url.Values{"strong": {"true"}}, &p); err != nil {
		return Pin{}, err
	}
	return p.pin(), nil
}

// CheckPin returns the PIN with the given ID, with its token once the owner
// let it sign in. It returns ErrPinExpired once plex.tv forgot it.
func (c *Client) CheckPin(ctx context.Context, id int64) (Pin, error) {
	var p pin
	err := c.tv(ctx, http.MethodGet, "/api/v2/pins/"+strconv.FormatInt(id, 10), nil, &p)
	if httpjson.IsStatus(err, http.StatusNotFound) {
		return Pin{}, ErrPinExpired
	}
	if err != nil {
		return Pin{}, err
	}
	return p.pin(), nil
}

// AuthURL returns the page where the owner lets the PIN with the given code
// sign in, as Arrumarr.
func (c *Client) AuthURL(code string) string {
	q := url.Values{"clientID": {c.clientID}, "code": {code}, "context[device][product]": {product}}
	// plex.tv reads them from the fragment.
	return authURL + "#?" + q.Encode()
}
