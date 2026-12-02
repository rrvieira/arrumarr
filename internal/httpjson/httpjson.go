// Package httpjson holds the plumbing shared by the JSON API clients.
package httpjson

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
)

// maxErrorBody bounds how much of an unexpected response is read, enough
// for the JSON errors of Radarr and Sonarr, stack trace included, and
// maxErrorText how much of it an error tells.
const (
	maxErrorBody = 64 << 10
	maxErrorText = 300
)

// StatusError reports a response whose status code was not a success.
type StatusError struct {
	StatusCode int
	Body       string
}

func (e *StatusError) Error() string {
	if msg := e.message(); msg != "" {
		return fmt.Sprintf("unexpected status %d: %s", e.StatusCode, msg)
	}
	return fmt.Sprintf("unexpected status %d", e.StatusCode)
}

// message returns what the body says went wrong: the first line of its
// "message", for the JSON errors of Radarr and Sonarr, which also hold a
// stack trace, or else the body itself.
func (e *StatusError) message() string {
	var body struct {
		Message string `json:"message"`
	}
	if json.Unmarshal([]byte(e.Body), &body) == nil && strings.TrimSpace(body.Message) != "" {
		line, _, _ := strings.Cut(strings.TrimSpace(body.Message), "\n")
		return strings.TrimSpace(line)
	}
	if r := []rune(e.Body); len(r) > maxErrorText {
		return string(r[:maxErrorText-1]) + "…"
	}
	return e.Body
}

// Transient reports whether err may well not happen again: a server error,
// too many requests, or a failure of the network.
func Transient(err error) bool {
	if se, ok := errors.AsType[*StatusError](err); ok {
		return se.StatusCode >= 500 || se.StatusCode == http.StatusTooManyRequests
	}
	_, ok := errors.AsType[net.Error](err)
	return ok
}

// IsStatus reports whether err is a StatusError with the given status code.
func IsStatus(err error, code int) bool {
	se, ok := errors.AsType[*StatusError](err)
	return ok && se.StatusCode == code
}

// NewRequest returns a request for rawURL with query appended to it and, when
// body is not nil, body encoded as JSON.
func NewRequest(ctx context.Context, method, rawURL string, query url.Values, body any) (*http.Request, error) {
	if len(query) > 0 {
		rawURL += "?" + query.Encode()
	}

	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("encoding request body: %w", err)
		}
		r = bytes.NewReader(b)
	}

	req, err := http.NewRequestWithContext(ctx, method, rawURL, r)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return req, nil
}

// Do sends req and decodes the JSON response into out, unless out is nil.
// Any status other than a 2xx is reported as a *StatusError: the *arr
// services answer their changes with 200, 201 or 202, depending on the
// version.
//
// Errors never include the request URL, since several APIs take credentials
// in it: callers are expected to add their own context.
func Do(c *http.Client, req *http.Request, out any) error {
	resp, err := c.Do(req)
	if err != nil {
		if ue, ok := errors.AsType[*url.Error](err); ok {
			return ue.Err
		}
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
		return &StatusError{StatusCode: resp.StatusCode, Body: strings.TrimSpace(string(b))}
	}

	if out == nil {
		_, err := io.Copy(io.Discard, resp.Body)
		return err
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("decoding response: %w", err)
	}
	return nil
}
