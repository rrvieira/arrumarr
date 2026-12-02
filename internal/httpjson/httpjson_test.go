package httpjson

import (
	"errors"
	"net"
	"strings"
	"testing"
)

func TestStatusError(t *testing.T) {
	for _, tt := range []struct {
		err  *StatusError
		want string
	}{
		{&StatusError{StatusCode: 500, Body: `{"message": "database is locked\ndatabase is locked", "description": "code = Busy (5)\n   at System.Data..."}`}, "unexpected status 500: database is locked"},
		{&StatusError{StatusCode: 401}, "unexpected status 401"},
		{&StatusError{StatusCode: 502, Body: "Bad Gateway"}, "unexpected status 502: Bad Gateway"},
		{&StatusError{StatusCode: 500, Body: strings.Repeat("x", 1000)}, "unexpected status 500: " + strings.Repeat("x", maxErrorText-1) + "…"},
	} {
		if got := tt.err.Error(); got != tt.want {
			t.Errorf("Error() = %q, want %q", got, tt.want)
		}
	}
}

func TestTransient(t *testing.T) {
	for err, want := range map[error]bool{
		&StatusError{StatusCode: 500}:                                   true,
		&StatusError{StatusCode: 503}:                                   true,
		&StatusError{StatusCode: 429}:                                   true,
		&StatusError{StatusCode: 404}:                                   false,
		&StatusError{StatusCode: 401}:                                   false,
		&net.OpError{Op: "dial", Err: errors.New("connection refused")}: true,
		errors.New("decoding response: unexpected EOF"):                 false,
	} {
		if got := Transient(err); got != want {
			t.Errorf("Transient(%v) = %v, want %v", err, got, want)
		}
	}
}
