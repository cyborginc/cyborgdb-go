// client_wrapper.go
// Custom wrapper for the generated APIClient - DO NOT DELETE

package internal

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// Client wraps the generated APIClient with convenience methods
type Client struct {
	APIClient *APIClient
	baseURL   string
	apiKey    string
}

// NewClient creates a new internal client wrapper
func NewClient(baseURL, apiKey string, verifySSL bool) (*Client, error) {
	parsedURL, err := url.Parse(baseURL)
	if err != nil {
		return nil, fmt.Errorf("invalid base URL: %w", err)
	}

	cfg := NewConfiguration()
	cfg.Scheme = parsedURL.Scheme
	cfg.Host = parsedURL.Host

	// Keep any path prefix (e.g. a reverse-proxy mount at https://host/cyborgdb);
	// generated operations append "/v1/..." to this URL.
	cfg.Servers = []ServerConfiguration{
		{
			URL:         fmt.Sprintf("%s://%s%s", parsedURL.Scheme, parsedURL.Host, strings.TrimRight(parsedURL.EscapedPath(), "/")),
			Description: "CyborgDB API",
		},
	}

	if apiKey != "" {
		cfg.AddDefaultHeader("X-API-Key", apiKey)
	}

	cfg.HTTPClient = &http.Client{
		Transport: &http.Transport{
			TLSClientConfig:     &tls.Config{InsecureSkipVerify: !verifySSL},
			MaxIdleConns:        100,
			MaxIdleConnsPerHost: 100,
			MaxConnsPerHost:     100,
		},
		CheckRedirect: sameOriginRedirect,
	}

	apiClient := NewAPIClient(cfg)
	return &Client{
		APIClient: apiClient,
		baseURL:   baseURL,
		apiKey:    apiKey,
	}, nil
}

// sameOriginRedirect refuses redirects to another scheme, host, or port. Go
// strips Authorization and cookies across hosts but forwards every other
// header, so X-API-Key and X-Index-Key would reach the new host, as would an
// index_key body resent on a 307/308. Same-origin redirects are followed, up
// to the default limit of 10.
func sameOriginRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	if from := via[0].URL; req.URL.Scheme != from.Scheme || req.URL.Host != from.Host {
		return fmt.Errorf("refusing redirect from %s://%s to another origin %s://%s", from.Scheme, from.Host, req.URL.Scheme, req.URL.Host)
	}
	return nil
}

// ListIndexes returns all encrypted index names
func (c *Client) ListIndexes(ctx context.Context) ([]string, error) {
	resp, _, err := c.APIClient.DefaultAPI.ListIndexes(ctx).Execute()
	if err != nil {
		return nil, fmt.Errorf("failed to list indexes: %w", err)
	}
	return resp.Indexes, nil
}

// GetHealth checks the health status of the service
func (c *Client) GetHealth(ctx context.Context) (map[string]string, error) {
	health, _, err := c.APIClient.DefaultAPI.HealthCheck(ctx).Execute()
	if err != nil {
		return nil, fmt.Errorf("health check failed: %w", err)
	}
	return health, nil
}
