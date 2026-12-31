package ado

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"time"
)

// fileBody is a request body sent as it is, not as JSON.
type fileBody []byte

// uploadTimeout covers a file of MaxImageBytes on a slow line.
const uploadTimeout = 2 * time.Minute

// Attach uploads a file to a pull request and returns its address, to use
// in a comment or the description. name must not be taken on that pull
// request.
func (c *Client) Attach(ctx context.Context, pr PullRequest, name string, data []byte) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, uploadTimeout)
	defer cancel()
	var out struct {
		URL string `json:"url"`
	}
	path := pr.prPath() + "/attachments/" + url.PathEscape(name)
	if err := c.do(ctx, http.MethodPost, path, v71(), fileBody(data), &out); err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return "", errors.New("timed out")
		}
		return "", err
	}
	if out.URL == "" {
		return "", errors.New("the server gave no address for it")
	}
	return out.URL, nil
}
