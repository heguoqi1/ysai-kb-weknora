package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Tencent/WeKnora/internal/config"
)

const (
	directoryHTTPTimeout     = 10 * time.Second
	directoryDefaultLimit    = 20
	directoryMaxLimit        = 80
	directoryMaxResponseSize = 1 << 20
	directorySearchPath      = "/v1/admin/directory/search"
)

// ErrDirectoryUnavailable is returned when directory search cannot be completed.
var ErrDirectoryUnavailable = errors.New("directory unavailable")

// DirectoryMember is one staff hit from ysai-gateway directory search.
type DirectoryMember struct {
	UserID string `json:"user_id"`
	Name   string `json:"name"`
}

// DirectoryClient searches WeCom staff through ysai-gateway.
type DirectoryClient struct {
	cfg        *config.DirectoryConfig
	httpClient *http.Client
}

// NewDirectoryClient builds a directory search client. A nil or incomplete
// config is allowed; Search then returns ErrDirectoryUnavailable.
func NewDirectoryClient(cfg *config.DirectoryConfig) *DirectoryClient {
	return &DirectoryClient{
		cfg:        cfg,
		httpClient: &http.Client{Timeout: directoryHTTPTimeout},
	}
}

type directorySearchResponse struct {
	Items []DirectoryMember `json:"items"`
}

// Search looks up directory members by name or userid. A blank query returns
// an empty slice without calling the gateway.
func (c *DirectoryClient) Search(ctx context.Context, query string, limit int) ([]DirectoryMember, error) {
	if c == nil || c.cfg == nil || !c.cfg.IsConfigured() {
		return nil, fmt.Errorf("%w", ErrDirectoryUnavailable)
	}
	query = strings.TrimSpace(query)
	if query == "" {
		return []DirectoryMember{}, nil
	}
	if limit <= 0 {
		limit = directoryDefaultLimit
	}
	if limit > directoryMaxLimit {
		limit = directoryMaxLimit
	}

	base := strings.TrimRight(strings.TrimSpace(c.cfg.GatewayBaseURL), "/")
	endpoint, err := url.Parse(base + directorySearchPath)
	if err != nil {
		return nil, fmt.Errorf("%w", ErrDirectoryUnavailable)
	}
	q := endpoint.Query()
	q.Set("q", query)
	q.Set("limit", strconv.Itoa(limit))
	endpoint.RawQuery = q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("%w", ErrDirectoryUnavailable)
	}
	req.Header.Set("Authorization", "Bearer "+c.cfg.GatewayAuthToken)
	req.Header.Set("X-Gateway-Admin-Token", c.cfg.GatewayAdminToken)
	req.Header.Set("X-Admin-Userid", c.cfg.AdminUserID)

	client := c.httpClient
	if client == nil {
		client = &http.Client{Timeout: directoryHTTPTimeout}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w", ErrDirectoryUnavailable)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, directoryMaxResponseSize))
		return nil, fmt.Errorf("%w", ErrDirectoryUnavailable)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, directoryMaxResponseSize))
	if err != nil {
		return nil, fmt.Errorf("%w", ErrDirectoryUnavailable)
	}
	var payload directorySearchResponse
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("%w", ErrDirectoryUnavailable)
	}

	out := make([]DirectoryMember, 0, len(payload.Items))
	for _, item := range payload.Items {
		if strings.TrimSpace(item.UserID) == "" {
			continue
		}
		out = append(out, DirectoryMember{UserID: item.UserID, Name: item.Name})
	}
	return out, nil
}
