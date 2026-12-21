package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/Tencent/WeKnora/internal/config"
)

const (
	// wecomHTTPTimeout bounds a single call to the WeCom API.
	wecomHTTPTimeout = 20 * time.Second
	// wecomTokenSkew makes the client renew the access token slightly
	// before it actually expires, so a token cannot die mid-request.
	wecomTokenSkew = 60 * time.Second
	// wecomMaxResponseBytes caps how much of a WeCom response is read.
	wecomMaxResponseBytes = 1 << 20
)

// WeComClient talks to the WeCom API for login: it exchanges an OAuth code
// for the userid of the member who scanned the code. The access token is
// cached in memory until shortly before it expires.
type WeComClient struct {
	httpClient *http.Client
	baseURL    string
	corpID     string
	secret     string

	mu       sync.Mutex
	token    string
	tokenExp time.Time
}

// NewWeComClient builds a client from the wecom_auth config section.
func NewWeComClient(cfg *config.WeComAuthConfig) *WeComClient {
	client := &WeComClient{
		httpClient: &http.Client{Timeout: wecomHTTPTimeout},
		baseURL:    strings.TrimRight(cfg.BaseURL(), "/"),
	}
	if cfg != nil {
		client.corpID = cfg.CorpID
		client.secret = cfg.Secret
	}
	return client
}

type wecomTokenResponse struct {
	ErrCode     int    `json:"errcode"`
	ErrMsg      string `json:"errmsg"`
	AccessToken string `json:"access_token"`
	ExpiresIn   int    `json:"expires_in"`
}

type wecomUserInfoResponse struct {
	ErrCode int    `json:"errcode"`
	ErrMsg  string `json:"errmsg"`
	UserID  string `json:"UserId"`
}

// wecomTokenRejected reports whether a getuserinfo errcode means the access
// token was refused: 40014 invalid access_token, 40001 invalid credential,
// 42001 access_token expired. The cached token is stale (rotated secret,
// server-side invalidation) even though it has not reached its expiry.
func wecomTokenRejected(errCode int) bool {
	switch errCode {
	case 40014, 40001, 42001:
		return true
	default:
		return false
	}
}

// GetUserID exchanges the OAuth code from the login callback for the WeCom
// userid of the member who logged in. When WeCom rejects the cached access
// token, the token is dropped and the call retried once with a fresh one, so
// a rotated secret does not lock every login out until the cached token's
// expires_in runs out.
func (c *WeComClient) GetUserID(ctx context.Context, code string) (string, error) {
	resp, err := c.getUserInfo(ctx, code)
	if err != nil {
		return "", err
	}
	if wecomTokenRejected(resp.ErrCode) {
		c.clearToken()
		resp, err = c.getUserInfo(ctx, code)
		if err != nil {
			return "", err
		}
	}
	if resp.ErrCode != 0 {
		return "", fmt.Errorf("wecom getuserinfo: %d %s", resp.ErrCode, resp.ErrMsg)
	}
	if resp.UserID == "" {
		return "", fmt.Errorf("wecom getuserinfo: response has no UserId")
	}
	return resp.UserID, nil
}

// getUserInfo calls auth/getuserinfo with a valid access token.
func (c *WeComClient) getUserInfo(ctx context.Context, code string) (wecomUserInfoResponse, error) {
	var resp wecomUserInfoResponse
	token, err := c.accessToken(ctx)
	if err != nil {
		return resp, err
	}
	if err := c.getJSON(ctx, "/cgi-bin/auth/getuserinfo", url.Values{
		"access_token": {token},
		"code":         {code},
	}, &resp); err != nil {
		return resp, fmt.Errorf("wecom getuserinfo: %w", err)
	}
	return resp, nil
}

// clearToken drops the cached access token so the next call fetches a new one.
func (c *WeComClient) clearToken() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.token = ""
	c.tokenExp = time.Time{}
}

// accessToken returns a cached access token, fetching a new one when there
// is none or the cached one is about to expire.
func (c *WeComClient) accessToken(ctx context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token != "" && time.Now().Add(wecomTokenSkew).Before(c.tokenExp) {
		return c.token, nil
	}
	var resp wecomTokenResponse
	if err := c.getJSON(ctx, "/cgi-bin/gettoken", url.Values{
		"corpid":     {c.corpID},
		"corpsecret": {c.secret},
	}, &resp); err != nil {
		return "", fmt.Errorf("wecom gettoken: %w", err)
	}
	if resp.ErrCode != 0 {
		return "", fmt.Errorf("wecom gettoken: %d %s", resp.ErrCode, resp.ErrMsg)
	}
	if resp.AccessToken == "" {
		return "", fmt.Errorf("wecom gettoken: response has no access_token")
	}
	c.token = resp.AccessToken
	c.tokenExp = time.Now().Add(time.Duration(resp.ExpiresIn) * time.Second)
	return c.token, nil
}

// getJSON issues a GET against the WeCom API and decodes the JSON body into
// out. Errors never carry the request URL, which holds the secret or token.
func (c *WeComClient) getJSON(ctx context.Context, path string, query url.Values, out any) error {
	endpoint, err := url.Parse(c.baseURL + path)
	if err != nil {
		return fmt.Errorf("bad endpoint: %w", err)
	}
	endpoint.RawQuery = query.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		// A transport error is a *url.Error that repeats the request URL,
		// which carries the corp secret or the access token. Keep only the
		// underlying cause so the credential cannot reach a log or response.
		var urlErr *url.Error
		if errors.As(err, &urlErr) && urlErr.Err != nil {
			err = urlErr.Err
		}
		return fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("http status %d", resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, wecomMaxResponseBytes)).Decode(out); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	return nil
}

// BuildWeComLoginURL builds the URL the browser is sent to for WeCom login.
// mode "qr" is the scan-to-login page for a desktop browser; mode "oauth" is
// the silent authorize page for a browser inside WeCom.
func BuildWeComLoginURL(cfg *config.WeComAuthConfig, mode, state string) (string, error) {
	if cfg == nil {
		return "", fmt.Errorf("wecom login url: config is nil")
	}
	if cfg.CorpID == "" || cfg.AgentID == "" || cfg.RedirectURI == "" || state == "" {
		return "", fmt.Errorf("wecom login url: corp_id, agent_id, redirect_uri and state are required")
	}
	appID := url.QueryEscape(cfg.CorpID)
	agentID := url.QueryEscape(cfg.AgentID)
	redirectURI := url.QueryEscape(cfg.RedirectURI)
	stateValue := url.QueryEscape(state)
	switch mode {
	case "qr":
		return "https://login.work.weixin.qq.com/wwlogin/sso/login?login_type=CorpApp" +
			"&appid=" + appID +
			"&agentid=" + agentID +
			"&redirect_uri=" + redirectURI +
			"&state=" + stateValue, nil
	case "oauth":
		return "https://open.weixin.qq.com/connect/oauth2/authorize?appid=" + appID +
			"&redirect_uri=" + redirectURI +
			"&response_type=code&scope=snsapi_base" +
			"&state=" + stateValue +
			"&agentid=" + agentID +
			"#wechat_redirect", nil
	default:
		return "", fmt.Errorf("wecom login url: unknown mode %q", mode)
	}
}
