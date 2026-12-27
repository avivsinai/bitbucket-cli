package bbdc

import (
	"context"
	"fmt"
	"net/url"
)

// RotateSecret triggers encryption key rotation via the secrets manager plugin.
func (c *Client) RotateSecret(ctx context.Context) error {
	req, err := c.http.NewRequest(ctx, "POST", "/rest/secrets-manager/1.0/keys/rotate", nil)
	if err != nil {
		return err
	}
	return c.http.Do(req, nil)
}

// LoggingConfig holds the log level of the root logger.
type LoggingConfig struct {
	Level string `json:"level"`
}

// GetLoggingConfig fetches the log level of the root logger.
func (c *Client) GetLoggingConfig(ctx context.Context) (*LoggingConfig, error) {
	req, err := c.http.NewRequest(ctx, "GET", "/rest/api/1.0/logs/rootLogger", nil)
	if err != nil {
		return nil, err
	}

	var body struct {
		LogLevel string `json:"logLevel"`
	}
	if err := c.http.Do(req, &body); err != nil {
		return nil, err
	}
	return &LoggingConfig{Level: body.LogLevel}, nil
}

// UpdateLoggingConfig sets the log level of the root logger: TRACE, DEBUG,
// INFO, WARN or ERROR.
func (c *Client) UpdateLoggingConfig(ctx context.Context, cfg LoggingConfig) error {
	if cfg.Level == "" {
		return fmt.Errorf("log level is required")
	}
	req, err := c.http.NewRequest(ctx, "PUT", "/rest/api/1.0/logs/rootLogger/"+url.PathEscape(cfg.Level), nil)
	if err != nil {
		return err
	}
	return c.http.Do(req, nil)
}
