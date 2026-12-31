package ado

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type roundTrip func(*http.Request) *http.Response

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r), nil }

func TestImageTokenGoesToAzureDevOpsOnly(t *testing.T) {
	sent := map[string]string{}
	c := NewClientAs("org", "", "tenant")
	c.token, c.tokenExpiry = "secret", time.Now().Add(time.Hour)
	c.http.Transport = roundTrip(func(r *http.Request) *http.Response {
		sent[r.URL.Host] = r.Header.Get("Authorization")
		resp := &http.Response{StatusCode: 200, Status: "200 OK", Header: http.Header{}, Body: io.NopCloser(strings.NewReader("img")), Request: r}
		if r.URL.Path == "/redirect" {
			resp.StatusCode = 302
			resp.Header.Set("Location", "https://cdn.example.com/x.png")
		}
		return resp
	})
	for _, u := range []string{
		"https://dev.azure.com/org/x.png", "https://org.visualstudio.com/redirect", "https://example.com/x.png",
		"https://dev.azure.com.evil.com/x.png", "https://evilvisualstudio.com/x.png", "https://dev.azure.com:8443/x.png",
	} {
		if b, err := c.Image(context.Background(), u); err != nil || string(b) != "img" {
			t.Fatalf("%s: %q %v", u, b, err)
		}
	}
	for host, auth := range sent {
		want := ""
		if host == "dev.azure.com" || host == "org.visualstudio.com" {
			want = "Bearer secret"
		}
		if auth != want {
			t.Errorf("%s got Authorization %q, want %q", host, auth, want)
		}
	}
	if len(sent) != 7 {
		t.Errorf("hosts reached: %v", sent)
	}
	if _, err := c.Image(context.Background(), "http://dev.azure.com/x.png"); err == nil {
		t.Error("plain http should be refused")
	}
}
