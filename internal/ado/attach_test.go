package ado

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestAttach(t *testing.T) {
	c := NewClient("org")
	c.token, c.tokenExpiry = "tok", time.Now().Add(time.Hour)
	c.http.Transport = roundTrip(func(r *http.Request) *http.Response {
		b, _ := io.ReadAll(r.Body)
		if r.Method != http.MethodPost || string(b) != "bytes" || r.Header.Get("Content-Type") != "application/octet-stream" ||
			!strings.HasSuffix(r.URL.EscapedPath(), "/pullRequests/7/attachments/a%20b.png") || r.URL.Host != "dev.azure.com" {
			t.Errorf("%s %s %q %v", r.Method, r.URL, b, r.Header)
		}
		return &http.Response{StatusCode: 201, Body: io.NopCloser(strings.NewReader(`{"url":"https://dev.azure.com/x"}`))}
	})
	u, err := c.Attach(context.Background(), PullRequest{ID: 7}, "a b.png", []byte("bytes"))
	if err != nil || u != "https://dev.azure.com/x" {
		t.Fatal(u, err)
	}
}
