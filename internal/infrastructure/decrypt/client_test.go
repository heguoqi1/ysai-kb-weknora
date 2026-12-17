package decrypt

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestFromEnv(t *testing.T) {
	t.Run("unset", func(t *testing.T) {
		t.Setenv("DECRYPT_SERVICE_URL", "")
		t.Setenv("DECRYPT_SERVICE_TOKEN", "")
		t.Setenv("DECRYPT_TIMEOUT_SECONDS", "")
		cfg := FromEnv()
		require.False(t, cfg.Configured())
		require.Equal(t, 300*time.Second, cfg.Timeout)
	})
	t.Run("set", func(t *testing.T) {
		t.Setenv("DECRYPT_SERVICE_URL", " http://127.0.0.1:8765/ ")
		t.Setenv("DECRYPT_SERVICE_TOKEN", "tok")
		t.Setenv("DECRYPT_TIMEOUT_SECONDS", "45")
		cfg := FromEnv()
		require.True(t, cfg.Configured())
		require.Equal(t, "http://127.0.0.1:8765", cfg.BaseURL)
		require.Equal(t, "tok", cfg.Token)
		require.Equal(t, 45*time.Second, cfg.Timeout)
	})
	t.Run("bad timeout falls back to 300s", func(t *testing.T) {
		t.Setenv("DECRYPT_SERVICE_URL", "http://x")
		t.Setenv("DECRYPT_SERVICE_TOKEN", "tok")
		t.Setenv("DECRYPT_TIMEOUT_SECONDS", "abc")
		require.Equal(t, 300*time.Second, FromEnv().Timeout)
	})
}

func TestDecrypt_SendsRequestAndDecodesParts(t *testing.T) {
	var gotAuth, gotFileName string
	var gotFile []byte
	gotForm := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		require.Equal(t, "/v1/decrypt", r.URL.Path)
		require.NoError(t, r.ParseMultipartForm(1<<20))
		f, h, err := r.FormFile("file")
		require.NoError(t, err)
		gotFileName = h.Filename
		gotFile, _ = io.ReadAll(f)
		for _, k := range []string{"userid", "agent_id", "session_id", "request_id"} {
			gotForm[k] = r.FormValue(k)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok": true, "job_id": "j1", "handler_id": "word_document", "source_name": "report.docx",
			"parts": []map[string]any{{
				"name": "body", "visible": true, "media_type": "text/plain",
				"filename": "report-decrypted.txt",
				"base64":   base64.StdEncoding.EncodeToString([]byte("明文正文")),
			}},
		})
	}))
	defer srv.Close()

	res, err := Decrypt(context.Background(),
		Config{BaseURL: srv.URL, Token: "tok", Timeout: 5 * time.Second},
		"report.docx", []byte("CIPHERTEXT"), Meta{UserID: "u1", RequestID: "r1"})

	require.NoError(t, err)
	require.Equal(t, "Bearer tok", gotAuth)
	require.Equal(t, "report.docx", gotFileName)
	require.Equal(t, []byte("CIPHERTEXT"), gotFile)
	require.Equal(t, "u1", gotForm["userid"])
	require.Equal(t, "r1", gotForm["request_id"])
	require.Equal(t, "", gotForm["agent_id"])
	require.Equal(t, "", gotForm["session_id"])
	require.Equal(t, "j1", res.JobID)
	require.Equal(t, "word_document", res.HandlerID)
	require.Len(t, res.Parts, 1)
	require.Equal(t, "report-decrypted.txt", res.Parts[0].Filename)
	require.Equal(t, "text/plain", res.Parts[0].MediaType)
	require.Equal(t, []byte("明文正文"), res.Parts[0].Content)
	require.True(t, res.Parts[0].Visible)
}

func TestDecrypt_FailureMapping(t *testing.T) {
	cases := []struct {
		name     string
		status   int
		body     string
		wantKind ErrorKind
		wantCode string
	}{
		{"rejected", 200, `{"ok":false,"code":"open_failed","message":"WPS / Word 都无法打开该文件"}`, KindRejected, "open_failed"},
		{"unauthorized", 401, `{"detail":{"code":"unauthorized"}}`, KindAuth, ""},
		{"not configured", 503, `{"detail":{"code":"not_configured"}}`, KindAuth, "not_configured"},
		{"service busy", 503, `{"detail":"Service Unavailable"}`, KindUnavailable, ""},
		{"server error", 500, `oops`, KindUnavailable, ""},
		{"not json", 200, `not json`, KindBadResponse, ""},
		{"empty parts", 200, `{"ok":true,"parts":[]}`, KindBadResponse, ""},
		{"bad base64", 200, `{"ok":true,"parts":[{"filename":"a.txt","base64":"!!!"}]}`, KindBadResponse, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			_, err := Decrypt(context.Background(),
				Config{BaseURL: srv.URL, Token: "tok", Timeout: 5 * time.Second},
				"a.docx", []byte("x"), Meta{})

			var de *Error
			require.ErrorAs(t, err, &de)
			require.Equal(t, tc.wantKind, de.Kind)
			if tc.wantCode != "" {
				require.Equal(t, tc.wantCode, de.Code)
			}
		})
	}
}

// http.ProxyFromEnvironment reads the environment once per process, so the
// proxy has to exist before the first request any test makes. Every other
// test talks to httptest servers on 127.0.0.1, which Go never proxies.
var (
	envProxyServer *httptest.Server
	envProxyHits   int
)

func TestMain(m *testing.M) {
	envProxyServer = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		envProxyHits++
		w.WriteHeader(http.StatusBadGateway)
	}))
	_ = os.Setenv("HTTP_PROXY", envProxyServer.URL)
	_ = os.Setenv("NO_PROXY", "")
	code := m.Run()
	envProxyServer.Close()
	os.Exit(code)
}

// The service address is operator-configured intranet. A proxy set through
// HTTP_PROXY must not see the bearer token, the ciphertext or the plaintext.
func TestDecrypt_IgnoresEnvironmentProxy(t *testing.T) {
	before := envProxyHits

	_, err := Decrypt(context.Background(),
		Config{BaseURL: "http://decrypt-service.invalid:8765", Token: "tok", Timeout: 5 * time.Second},
		"a.docx", []byte("x"), Meta{})

	var de *Error
	require.ErrorAs(t, err, &de)
	require.Equal(t, KindUnavailable, de.Kind)
	require.Equal(t, before, envProxyHits, "the decrypt request must not go through HTTP_PROXY")
}

// A response larger than maxResponseBytes is refused instead of being read
// into memory in full.
func TestDecrypt_RejectsOversizedResponse(t *testing.T) {
	original := maxResponseBytes
	maxResponseBytes = 1024
	t.Cleanup(func() { maxResponseBytes = original })

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true,"parts":[{"filename":"a.txt","base64":"`))
		for i := 0; i < 4; i++ {
			_, _ = w.Write([]byte(strings.Repeat("A", 4096)))
		}
		_, _ = w.Write([]byte(`"}]}`))
	}))
	defer srv.Close()

	_, err := Decrypt(context.Background(),
		Config{BaseURL: srv.URL, Token: "tok", Timeout: 5 * time.Second},
		"a.docx", []byte("x"), Meta{})

	var de *Error
	require.ErrorAs(t, err, &de)
	require.Equal(t, KindBadResponse, de.Kind)
}

func TestDecrypt_UnreachableAndTimeout(t *testing.T) {
	t.Run("unreachable", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		url := srv.URL
		srv.Close()

		_, err := Decrypt(context.Background(),
			Config{BaseURL: url, Token: "tok", Timeout: 2 * time.Second},
			"a.docx", []byte("x"), Meta{})

		var de *Error
		require.ErrorAs(t, err, &de)
		require.Equal(t, KindUnavailable, de.Kind)
	})
	t.Run("timeout", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(2 * time.Second)
		}))
		defer srv.Close()

		_, err := Decrypt(context.Background(),
			Config{BaseURL: srv.URL, Token: "tok", Timeout: 100 * time.Millisecond},
			"a.docx", []byte("x"), Meta{})

		var de *Error
		require.ErrorAs(t, err, &de)
		require.Equal(t, KindUnavailable, de.Kind)
	})
}
