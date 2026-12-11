// Package servarr talks to Radarr and Sonarr, which hold the movie and TV
// show libraries: what is in them, and the only place where Arrumarr
// changes anything, unmonitoring and deleting.
package servarr

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/rrvieira/arrumarr/internal/httpjson"
)

// Config tells how to reach a Radarr or Sonarr instance.
type Config struct {
	URL    string
	APIKey string
}

// retryWaits are how long a request that failed for a passing reason waits
// before each new attempt. Sonarr, on SQLite, answers "database is locked"
// when busy, as while deleting big files.
var retryWaits = []time.Duration{5 * time.Second, 15 * time.Second, 30 * time.Second}

// client holds the API plumbing shared by Radarr and Sonarr, whose v3 APIs
// are largely the same.
type client struct {
	name    string
	baseURL string
	apiKey  string
	http    *http.Client
	waits   []time.Duration
}

func newClient(name string, cfg Config, hc *http.Client) client {
	return client{
		name:    name,
		baseURL: strings.TrimRight(cfg.URL, "/"),
		apiKey:  cfg.APIKey,
		http:    hc,
		waits:   retryWaits,
	}
}

func (c *client) get(ctx context.Context, path string, query url.Values, out any) error {
	return c.do(ctx, http.MethodGet, path, query, nil, out)
}

// do sends a request, again after a while when it fails for a passing
// reason. A DELETE whose retry finds nothing succeeded: an attempt before
// deleted it.
func (c *client) do(ctx context.Context, method, path string, query url.Values, body, out any) error {
	for attempt := 0; ; attempt++ {
		err := c.once(ctx, method, path, query, body, out)
		if attempt > 0 && method == http.MethodDelete && httpjson.IsStatus(err, http.StatusNotFound) {
			return nil
		}
		if err == nil || !httpjson.Transient(err) || attempt == len(c.waits) {
			if err != nil {
				return fmt.Errorf("%s: %s %s: %w", c.name, method, path, err)
			}
			return nil
		}
		t := time.NewTimer(c.waits[attempt])
		select {
		case <-ctx.Done():
			t.Stop()
			return fmt.Errorf("%s: %s %s: %w", c.name, method, path, err)
		case <-t.C:
		}
	}
}

func (c *client) once(ctx context.Context, method, path string, query url.Values, body, out any) error {
	req, err := httpjson.NewRequest(ctx, method, c.baseURL+"/api/v3/"+path, query, body)
	if err != nil {
		return err
	}
	req.Header.Set("X-Api-Key", c.apiKey)
	return httpjson.Do(c.http, req, out)
}

// version returns the version of the instance, which tells that it can be
// reached with the API key.
func (c *client) version(ctx context.Context) (string, error) {
	var status struct {
		Version string `json:"version"`
	}
	if err := c.get(ctx, "system/status", nil, &status); err != nil {
		return "", err
	}
	return status.Version, nil
}

// Disk is the disk that holds a root folder, as Radarr or Sonarr sees it.
type Disk struct {
	// Folder is the root folder.
	Folder string
	Free   int64
	Total  int64
}

// disks returns the disk of each root folder. Root folders only tell their
// free space, and mounts their size too, so each folder takes the mount
// that holds it, the longest that is a prefix of its path.
func (c *client) disks(ctx context.Context) ([]Disk, error) {
	var folders []struct {
		Path string `json:"path"`
	}
	if err := c.get(ctx, "rootfolder", nil, &folders); err != nil {
		return nil, err
	}
	var mounts []struct {
		Path       string `json:"path"`
		FreeSpace  int64  `json:"freeSpace"`
		TotalSpace int64  `json:"totalSpace"`
	}
	if err := c.get(ctx, "diskspace", nil, &mounts); err != nil {
		return nil, err
	}
	disks := make([]Disk, 0, len(folders))
	for _, f := range folders {
		best := -1
		for i, m := range mounts {
			if within(f.Path, m.Path) && (best < 0 || len(m.Path) > len(mounts[best].Path)) {
				best = i
			}
		}
		if best < 0 {
			return nil, fmt.Errorf("%s: no disk holds the root folder %s", c.name, f.Path)
		}
		disks = append(disks, Disk{Folder: f.Path, Free: mounts[best].FreeSpace, Total: mounts[best].TotalSpace})
	}
	return disks, nil
}

// within tells whether p is dir, or lies under it.
func within(p, dir string) bool {
	p, dir = path.Clean(p), path.Clean(dir)
	return dir == "/" || p == dir || strings.HasPrefix(p, dir+"/")
}

type image struct {
	CoverType string `json:"coverType"`
	RemoteURL string `json:"remoteUrl"`
}

// posterURL returns the URL of the first poster among images, or "" if there
// is none.
func posterURL(images []image) string {
	for _, img := range images {
		if img.CoverType == "poster" {
			return img.RemoteURL
		}
	}
	return ""
}
