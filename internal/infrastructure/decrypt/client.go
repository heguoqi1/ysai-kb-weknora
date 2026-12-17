// Package decrypt is the HTTP client for ysai-decryption, the Windows
// service that opens Esafenet-encrypted Office and PDF files through
// WPS/Office COM and returns the plaintext in its response.
package decrypt

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

// defaultTimeout bounds one decrypt call when DECRYPT_TIMEOUT_SECONDS is
// unset or unusable. The service decrypts serially, so a call may also wait
// behind earlier files.
const defaultTimeout = 300 * time.Second

// client is deliberately separate from http.DefaultClient and uses the
// default transport: the service address is operator-configured intranet,
// not user input, so it does not go through the SSRF-safe dialer.
var client = &http.Client{}

// Config is the service address, bearer token and call timeout.
type Config struct {
	BaseURL string
	Token   string
	Timeout time.Duration
}

// FromEnv reads DECRYPT_SERVICE_URL, DECRYPT_SERVICE_TOKEN and
// DECRYPT_TIMEOUT_SECONDS. An unusable timeout falls back to 300 seconds.
func FromEnv() Config {
	cfg := Config{
		BaseURL: strings.TrimRight(strings.TrimSpace(os.Getenv("DECRYPT_SERVICE_URL")), "/"),
		Token:   strings.TrimSpace(os.Getenv("DECRYPT_SERVICE_TOKEN")),
		Timeout: defaultTimeout,
	}
	if secs, err := strconv.Atoi(strings.TrimSpace(os.Getenv("DECRYPT_TIMEOUT_SECONDS"))); err == nil && secs > 0 {
		cfg.Timeout = time.Duration(secs) * time.Second
	}
	return cfg
}

// Configured reports whether both the URL and the token are present.
func (c Config) Configured() bool {
	return c.BaseURL != "" && c.Token != ""
}

// Meta is the audit trail the service records for one job.
type Meta struct {
	UserID    string
	AgentID   string
	SessionID string
	RequestID string
}

// Part is one plaintext payload produced by a handler.
type Part struct {
	Name      string
	MediaType string
	Filename  string
	Content   []byte
	Visible   bool
}

// Result is a successful decrypt job.
type Result struct {
	JobID      string
	HandlerID  string
	SourceName string
	Parts      []Part
}

// ErrorKind tells the caller why a decrypt call failed.
type ErrorKind int

const (
	// KindUnavailable: the service could not be reached, timed out, or
	// answered 5xx. Retrying later may succeed.
	KindUnavailable ErrorKind = iota
	// KindRejected: the service opened the request and refused this file.
	KindRejected
	// KindAuth: the token is wrong, or the service has no token configured.
	KindAuth
	// KindBadResponse: the answer could not be understood.
	KindBadResponse
)

// Error is the single error type Decrypt returns.
type Error struct {
	Kind    ErrorKind
	Code    string
	Message string
}

func (e *Error) Error() string {
	if e.Code != "" {
		return fmt.Sprintf("decrypt %s: %s", e.Code, e.Message)
	}
	return "decrypt: " + e.Message
}

// Decrypt posts one file to /v1/decrypt and returns the plaintext parts.
func Decrypt(ctx context.Context, cfg Config, filename string, data []byte, meta Meta) (*Result, error) {
	body, contentType, err := encodeRequest(filename, data, meta)
	if err != nil {
		return nil, &Error{Kind: KindUnavailable, Message: err.Error()}
	}

	ctx, cancel := context.WithTimeout(ctx, cfg.Timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.BaseURL+"/v1/decrypt", body)
	if err != nil {
		return nil, &Error{Kind: KindUnavailable, Message: err.Error()}
	}
	req.Header.Set("Authorization", "Bearer "+cfg.Token)
	req.Header.Set("Content-Type", contentType)

	resp, err := client.Do(req)
	if err != nil {
		return nil, &Error{Kind: KindUnavailable, Message: err.Error()}
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, &Error{Kind: KindUnavailable, Message: err.Error()}
	}

	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return nil, &Error{Kind: KindAuth, Message: "解密服务 token 无效"}
	case resp.StatusCode == http.StatusServiceUnavailable:
		return nil, &Error{Kind: KindAuth, Code: detailCode(raw), Message: "解密服务未配置 token"}
	case resp.StatusCode >= 500:
		return nil, &Error{Kind: KindUnavailable, Message: fmt.Sprintf("解密服务错误 HTTP %d", resp.StatusCode)}
	case resp.StatusCode < 200 || resp.StatusCode >= 300:
		return nil, &Error{Kind: KindBadResponse, Message: fmt.Sprintf("解密服务返回 HTTP %d", resp.StatusCode)}
	}

	var payload struct {
		OK         bool   `json:"ok"`
		JobID      string `json:"job_id"`
		HandlerID  string `json:"handler_id"`
		SourceName string `json:"source_name"`
		Code       string `json:"code"`
		Message    string `json:"message"`
		Parts      []struct {
			Name      string `json:"name"`
			Visible   bool   `json:"visible"`
			MediaType string `json:"media_type"`
			Filename  string `json:"filename"`
			Base64    string `json:"base64"`
		} `json:"parts"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, &Error{Kind: KindBadResponse, Message: "解密服务返回非 JSON"}
	}
	if !payload.OK {
		return nil, &Error{Kind: KindRejected, Code: payload.Code, Message: payload.Message}
	}
	if len(payload.Parts) == 0 {
		return nil, &Error{Kind: KindBadResponse, Message: "解密结果没有可用明文"}
	}

	result := &Result{
		JobID:      payload.JobID,
		HandlerID:  payload.HandlerID,
		SourceName: payload.SourceName,
		Parts:      make([]Part, 0, len(payload.Parts)),
	}
	for _, p := range payload.Parts {
		content, err := base64.StdEncoding.DecodeString(p.Base64)
		if err != nil {
			return nil, &Error{Kind: KindBadResponse, Message: "解密结果 base64 无效"}
		}
		result.Parts = append(result.Parts, Part{
			Name:      p.Name,
			MediaType: p.MediaType,
			Filename:  p.Filename,
			Content:   content,
			Visible:   p.Visible,
		})
	}
	return result, nil
}

func encodeRequest(filename string, data []byte, meta Meta) (io.Reader, string, error) {
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)

	part, err := writer.CreateFormFile("file", filename)
	if err != nil {
		return nil, "", err
	}
	if _, err := part.Write(data); err != nil {
		return nil, "", err
	}
	for _, field := range []struct{ key, value string }{
		{"userid", meta.UserID},
		{"agent_id", meta.AgentID},
		{"session_id", meta.SessionID},
		{"request_id", meta.RequestID},
	} {
		if err := writer.WriteField(field.key, field.value); err != nil {
			return nil, "", err
		}
	}
	if err := writer.Close(); err != nil {
		return nil, "", err
	}
	return &buf, writer.FormDataContentType(), nil
}

// detailCode reads the code FastAPI puts under "detail" on HTTP errors.
func detailCode(raw []byte) string {
	var body struct {
		Detail struct {
			Code string `json:"code"`
		} `json:"detail"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return ""
	}
	return body.Detail.Code
}
