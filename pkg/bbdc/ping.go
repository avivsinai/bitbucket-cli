package bbdc

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/avivsinai/bitbucket-cli/pkg/httpx"
)

// Ping issues a lightweight request to populate telemetry such as rate limits.
func (c *Client) Ping(ctx context.Context) error {
	req, err := c.http.NewRequest(ctx, "GET", "/rest/api/1.0/application-properties", nil)
	if err != nil {
		return err
	}
	return c.http.Do(req, nil)
}

// ServerVersion returns the Bitbucket Data Center version, such as "9.2.1".
func (c *Client) ServerVersion(ctx context.Context) (string, error) {
	req, err := c.http.NewRequest(ctx, "GET", "/rest/api/1.0/application-properties", nil)
	if err != nil {
		return "", err
	}
	var props struct {
		Version string `json:"version"`
	}
	if err := c.http.Do(req, &props); err != nil {
		return "", err
	}
	if props.Version == "" {
		return "", fmt.Errorf("server did not report a version")
	}
	return props.Version, nil
}

// versionAtLeast reports whether a dotted version is at least major.minor.
func versionAtLeast(version string, major, minor int) bool {
	parts := strings.SplitN(version, ".", 3)
	gotMajor, err := strconv.Atoi(parts[0])
	if err != nil {
		return false
	}
	gotMinor := 0
	if len(parts) > 1 {
		if gotMinor, err = strconv.Atoi(parts[1]); err != nil {
			return false
		}
	}
	return gotMajor > major || (gotMajor == major && gotMinor >= minor)
}

// RateLimit returns the last observed rate limit headers.
func (c *Client) RateLimit() httpx.RateLimit {
	return c.http.RateLimitState()
}
