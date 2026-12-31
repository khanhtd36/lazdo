package ado

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// MaxImageBytes is the largest image file that is downloaded.
const MaxImageBytes = 20 << 20

// IsADOURL reports whether u is on Azure DevOps, whose images need (and
// whose hosts alone may see) the account's token.
func IsADOURL(u string) bool {
	p, err := url.Parse(u)
	return err == nil && isADO(p)
}

func isADO(u *url.URL) bool {
	host := strings.ToLower(u.Host) // with any port: only the default one counts
	return u.Scheme == "https" && (host == "dev.azure.com" || strings.HasSuffix(host, ".visualstudio.com"))
}

// Image downloads the image at rawURL, which can be on any https host. The
// token goes to Azure DevOps only, on redirects too.
func (c *Client) Image(ctx context.Context, rawURL string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "https" {
		return nil, errors.New("not an https address")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	if isADO(u) {
		token, err := c.accessToken(ctx)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+token)
	}
	web := *c.http
	web.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		switch {
		case len(via) >= 5:
			return errors.New("too many redirects")
		case req.URL.Scheme != "https":
			return errors.New("redirected off https")
		case !isADO(req.URL):
			req.Header.Del("Authorization")
		}
		return nil
	}
	resp, err := web.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, errors.New("timed out")
		}
		var ue *url.Error // its text repeats the whole address
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New(resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, MaxImageBytes+1))
	if err != nil {
		return nil, err
	}
	if len(b) > MaxImageBytes {
		return nil, fmt.Errorf("over %d MB", MaxImageBytes>>20)
	}
	return b, nil
}
