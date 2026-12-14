// client_wrapper.go
// Custom wrapper for the generated APIClient - DO NOT DELETE

package internal

import (
	"context"
	"crypto/tls"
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
		CheckRedirect: refuseRedirect,
	}

	apiClient := NewAPIClient(cfg)
	return &Client{
		APIClient: apiClient,
		baseURL:   baseURL,
		apiKey:    apiKey,
	}, nil
}

// refuseRedirect never follows a redirect. Go strips Authorization and cookies
// across hosts but forwards every other header, so X-API-Key and
// X-Encryption-Key would reach wherever the redirect points, as would an
// encryption_key body resent on a 307/308. The service never redirects its API, so a 3xx means the base
// URL or something in front of the service is misconfigured; the caller gets
// the 3xx as an error naming where it pointed. cyborgdb-py and cyborgdb-js
// refuse redirects the same way.
func refuseRedirect(req *http.Request, via []*http.Request) error {
	return fmt.Errorf("refusing to follow a redirect from %s to %s: check the client's base URL", via[0].URL, req.URL)
}

// ListCollections returns all encrypted collection names
func (c *Client) ListCollections(ctx context.Context) ([]string, error) {
	resp, _, err := c.APIClient.CollectionsAPI.ListCollections(ctx).Execute()
	if err != nil {
		return nil, fmt.Errorf("failed to list collections: %w", err)
	}
	return resp.Collections, nil
}

// GetHealth checks the health status of the service
func (c *Client) GetHealth(ctx context.Context) (map[string]string, error) {
	health, _, err := c.APIClient.ServiceAPI.HealthCheck(ctx).Execute()
	if err != nil {
		return nil, fmt.Errorf("health check failed: %w", err)
	}
	return health, nil
}
