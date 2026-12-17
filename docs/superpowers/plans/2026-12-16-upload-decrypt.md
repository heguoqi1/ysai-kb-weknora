# 上传解密接入 Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** WeKnora 知识库的上传文件和上传文件夹在存盘前经 ysai-decryption 解密，明文入库，下载和预览是明文；解密失败时拒绝上传。

**Architecture:** 新增 `internal/infrastructure/decrypt` 包，作为 ysai-decryption 的 HTTP 客户端，配置从环境变量读。在 `knowledgeService.createKnowledgeFromFile` 里，类型校验之后、算哈希之前调用它，用解密结果重建 `multipart.FileHeader` 和文件名。之后的去重、配额、存盘、入队、解析、下载、预览都不改。

**Tech Stack:** Go 1.26（`go.mod`），标准库 `net/http` 和 `mime/multipart`，现有 `werrors` 错误类型，`httptest` 加 `testify/require` 做测试。

**Spec:** `docs/superpowers/specs/2026-12-16-upload-decrypt-design.md`

## Global Constraints

- 只改 WeKnora。不改 `ysai-decryption`，不改前端。
- 不判断文件是不是密文。以下 8 种扩展名全送解密：xlsx、xlsm、xls、et、docx、doc、wps、pdf。其余类型不送。
- 文件名保留原基本名，扩展名取解密返回的 part 的扩展名。不加 `-decrypted`。
- `DECRYPT_SERVICE_URL` 或 `DECRYPT_SERVICE_TOKEN` 为空时不解密，行为和现在完全一样。
- 不改 `NewKnowledgeService` 的构造函数。
- 不把明文内容写进日志。
- 仓库在 `main` 分支。动手前先 `git checkout -b feat/upload-decrypt`。是否提交、推送由用户决定；计划里的提交步骤在用户同意后执行。
- WSL 里没有 Go。测试在容器里跑：
  `docker run --rm -v "$PWD":/src -v weknora-gomod:/go/pkg/mod -w /src golang:1.26-bookworm go test <包路径> -v`
  拉不到模块时加 `-e GOPROXY=https://goproxy.cn,direct`。`anydoc` 默认不链接，service 包不用 cgo。
- 重建 app 容器前要用户同意。

## Review Focus

1. 解密服务连不上或超时：上传被拒，返回 503，不入库。测试：Task 2 的 `TestDecrypt_UnreachableAndTimeout`，Task 3 的 `TestCreateKnowledgeFromFile_DecryptUnreachableCreatesNothing`。
2. 文件本身解不开（服务返回 `ok: false`）：返回 400，消息带 code，不入库。测试：Task 3 的 `TestCreateKnowledgeFromFile_DecryptRejectionCreatesNothing`。
3. 非 8 种扩展名：不发解密请求。测试：Task 3 的 `TestCreateKnowledgeFromFile_SkipsDecryptForOtherTypes`。
4. 未配置解密服务：不发请求，原样入库。测试：Task 3 的 `TestCreateKnowledgeFromFile_SkipsDecryptWhenNotConfigured`。
5. Excel 退回 CSV：按 `.csv` 存，不是按 `.xlsx`。测试：Task 3 的 `TestCreateKnowledgeFromFile_StoresCsvFallbackWithCsvExtension`。

## File Structure

- 新建 `internal/infrastructure/decrypt/client.go`：HTTP 客户端，配置、请求、响应解析、错误分类。
- 新建 `internal/infrastructure/decrypt/client_test.go`：客户端测试。
- 新建 `internal/application/service/knowledge_create_decrypt.go`：扩展名集合、上传入口的解密调用、错误到 `AppError` 的映射。
- 新建 `internal/application/service/knowledge_create_decrypt_test.go`：服务层测试。
- 改 `internal/application/service/knowledge_create.go`：插入一次调用。
- 改 `.env.example`：写三个环境变量。

---

### Task 1: 前置，Windows 侧解密服务跑通

**Files:** 不改仓库里的文件。

**Interfaces:**
- Produces: 一个在 Windows 侧 `127.0.0.1:8765` 上运行的 ysai-decryption，能解开这台电脑上的亿赛通加密文件。后面 Task 5 要用它。

- [ ] **Step 1: 确认 Windows 侧环境已就绪**

```bash
powershell.exe -NoProfile -Command 'D:\Git\.venv\ysai\Scripts\python.exe -c "import fastapi, uvicorn, win32com.client, openpyxl; print(1)"'
```

预期：输出 `1`。环境已由 `D:\Python\Python312\python.exe -m venv D:\Git\.venv\ysai` 建好，并装了 `ysai-decryption/requirements.txt`。

- [ ] **Step 2: 启动服务，数据目录放在本地 Windows 盘**

SQLite 不能放在 `\\wsl.localhost` 路径上，会报 `database is locked`。`DECRYPT_DATA_DIR` 要指向本地盘。

```bash
timeout 20 powershell.exe -NoProfile -Command '
[Console]::OutputEncoding = [System.Text.Encoding]::UTF8
$root = "\\wsl.localhost\Ubuntu\home\hgq\ysai_demo\ysai-agent-llm-wiki\ysai-decryption"
$env:DECRYPT_TOKEN = ((Get-Content "$root\.env" | Where-Object { $_ -match "^DECRYPT_TOKEN=" }) -split "=", 2)[1].Trim().Trim([char]34).Trim([char]39)
$env:DECRYPT_HOST = "127.0.0.1"
$env:DECRYPT_PORT = "8765"
$env:DECRYPT_DATA_DIR = "D:\Git\ysai-decryption-data"
Start-Process -FilePath "D:\Git\.venv\ysai\Scripts\python.exe" -ArgumentList "-m","app" -WorkingDirectory $root -WindowStyle Hidden -RedirectStandardOutput "D:\Git\ysai-decryption.out.log" -RedirectStandardError "D:\Git\ysai-decryption.err.log"
'
```

预期：命令到 20 秒被 `timeout` 结束是正常的，服务进程是独立进程，继续运行。日志在 `D:\Git\ysai-decryption.err.log`。

- [ ] **Step 3: 探活**

```bash
powershell.exe -NoProfile -Command 'Invoke-RestMethod -Uri "http://127.0.0.1:8765/healthz" -TimeoutSec 8 | ConvertTo-Json -Compress'
```

预期：`{"status":"ok","app":"ysai-decryption",...,"platform":"windows"}`。起不来就看 `D:\Git\ysai-decryption.err.log` 的末尾。

- [ ] **Step 4: 用真实加密文件测一次解密**

```bash
powershell.exe -NoProfile -Command '
[Console]::OutputEncoding = [System.Text.Encoding]::UTF8
$root = "\\wsl.localhost\Ubuntu\home\hgq\ysai_demo\ysai-agent-llm-wiki\ysai-decryption"
$tok = ((Get-Content "$root\.env" | Where-Object { $_ -match "^DECRYPT_TOKEN=" }) -split "=", 2)[1].Trim().Trim([char]34).Trim([char]39)
$code = & curl.exe -sS -m 300 -o "D:\Git\decrypt-spike.json" -w "%{http_code}" -X POST "http://127.0.0.1:8765/v1/decrypt" -H "Authorization: Bearer $tok" -F "file=@D:\工作文档\抖音分析-本地推-竞品.xlsx" -F "userid=local-spike" -F "request_id=spike-1"
"http " + $code
$j = Get-Content "D:\Git\decrypt-spike.json" -Raw | ConvertFrom-Json
"ok " + $j.ok + " code " + $j.code + " handler " + $j.handler_id
"msg " + $j.message
foreach ($p in $j.parts) { $bytes = [Convert]::FromBase64String($p.base64); "part " + $p.name + " | " + $p.media_type + " | " + $p.filename + " | bytes " + $bytes.Length + " | head " + (($bytes[0..3] | ForEach-Object { $_.ToString("x2") }) -join "") }
Remove-Item "D:\Git\decrypt-spike.json" -Force
'
```

预期：`http 200`，`ok True`，`handler excel_workbook`，part 文件名以 `-decrypted.xlsx` 结尾，`head 504b0304`（zip 头，说明是明文工作簿）。

- [ ] **Step 5: 结果不对就停**

`ok False` 时停下，把 `code` 和 `msg` 报给用户，不要继续后面的任务。常见原因：`open_failed` 表示 COM 拉起的 WPS 不在亿赛通白名单里，或者文件打不开。

---

### Task 2: 解密客户端包

**Files:**
- Create: `internal/infrastructure/decrypt/client.go`
- Test: `internal/infrastructure/decrypt/client_test.go`

**Interfaces:**
- Consumes: 无。
- Produces:

```go
package decrypt

type Config struct {
    BaseURL string
    Token   string
    Timeout time.Duration
}

func FromEnv() Config
func (c Config) Configured() bool

type Meta struct {
    UserID    string
    AgentID   string
    SessionID string
    RequestID string
}

type Part struct {
    Name      string
    MediaType string
    Filename  string
    Content   []byte
    Visible   bool
}

type Result struct {
    JobID      string
    HandlerID  string
    SourceName string
    Parts      []Part
}

type ErrorKind int

const (
    KindUnavailable ErrorKind = iota // 连不上、超时、5xx
    KindRejected                     // 服务返回 ok:false
    KindAuth                         // 401，或 503（服务端没配 token）
    KindBadResponse                  // 非 JSON、parts 为空、base64 无效、其他 4xx
)

type Error struct {
    Kind    ErrorKind
    Code    string
    Message string
}

func (e *Error) Error() string

func Decrypt(ctx context.Context, cfg Config, filename string, data []byte, meta Meta) (*Result, error)
```

- [ ] **Step 1: 写失败的测试**

`internal/infrastructure/decrypt/client_test.go`：

```go
package decrypt

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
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
```

- [ ] **Step 2: 跑测试，确认失败**

```bash
docker run --rm -v "$PWD":/src -v weknora-gomod:/go/pkg/mod -w /src golang:1.26-bookworm go test ./internal/infrastructure/decrypt/... -v
```

预期：编译失败，`undefined: FromEnv`、`undefined: Decrypt` 之类。

- [ ] **Step 3: 实现 `internal/infrastructure/decrypt/client.go`**

按上面的 Interfaces 写。实现要点：

- `FromEnv`：`DECRYPT_SERVICE_URL` 去掉首尾空白和结尾的 `/`；`DECRYPT_SERVICE_TOKEN` 去掉首尾空白；`DECRYPT_TIMEOUT_SECONDS` 按整数秒解析，解析失败或小于等于 0 时用 300 秒。`Configured` 是 URL 和 token 都非空。
- `Decrypt`：用 `context.WithTimeout(ctx, cfg.Timeout)`，用独立的 `http.Client`，不要挂 `utils.SSRFSafeDialContext`。
- 请求：`POST {BaseURL}/v1/decrypt`，头 `Authorization: Bearer {Token}`，multipart 字段 `file`（文件名用 `filename` 参数，内容 `data`）、`userid`、`agent_id`、`session_id`、`request_id`。
- 响应分类：
  - 传输层错误（含超时）→ `KindUnavailable`。
  - HTTP 401 → `KindAuth`。
  - HTTP 503 → `KindAuth`，`Code` 取响应体里的 `detail.code`（没有就留空）。
  - 其他 5xx → `KindUnavailable`。
  - 其他非 2xx → `KindBadResponse`。
  - 响应体不是合法 JSON → `KindBadResponse`。
  - `ok` 为 false → `KindRejected`，`Code` 和 `Message` 取响应体。
  - `parts` 为空，或某个 part 的 `base64` 解不出来 → `KindBadResponse`。
  - 成功 → `Result`，每个 part 的 `base64` 解码进 `Content`。
- 所有错误都包成 `*Error`，用 `errors.As` 能取到。

- [ ] **Step 4: 跑测试，确认通过**

```bash
docker run --rm -v "$PWD":/src -v weknora-gomod:/go/pkg/mod -w /src golang:1.26-bookworm go test ./internal/infrastructure/decrypt/... -v
```

预期：全部 PASS。

- [ ] **Step 5: 提交（用户同意后）**

```bash
git add internal/infrastructure/decrypt/client.go internal/infrastructure/decrypt/client_test.go
git commit -m "feat(knowledge): add ysai-decryption HTTP client"
```

---

### Task 3: 上传入口接入解密

**Files:**
- Create: `internal/application/service/knowledge_create_decrypt.go`
- Create: `internal/application/service/knowledge_create_decrypt_test.go`
- Modify: `internal/application/service/knowledge_create.go`

**Interfaces:**
- Consumes: Task 2 的 `decrypt.Config`、`decrypt.FromEnv`、`decrypt.Decrypt`、`decrypt.Meta`、`decrypt.Error`、`decrypt.ErrorKind`。
- Produces:

```go
// decryptUploadIfNeeded routes an upload through ysai-decryption when its
// extension is one the service can decrypt and the service is configured.
// It returns the plaintext file header and its file name on success, the
// original ones when decryption does not apply, and an *werrors.AppError
// when decryption was required and failed.
func decryptUploadIfNeeded(
	ctx context.Context, file *multipart.FileHeader, fileName string,
) (*multipart.FileHeader, string, error)
```

- [ ] **Step 1: 写失败的测试**

`internal/application/service/knowledge_create_decrypt_test.go`：

```go
package service

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"

	werrors "github.com/Tencent/WeKnora/internal/errors"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/stretchr/testify/require"
)

// decryptCaptureFileService records what the upload path hands to storage.
type decryptCaptureFileService struct {
	createKnowledgeFileServiceStub
	savedName    string
	savedContent []byte
}

func (s *decryptCaptureFileService) SaveFile(
	ctx context.Context, file *multipart.FileHeader, tenantID uint64, knowledgeID string,
) (string, error) {
	s.saveCalls++
	s.savedWithKnowledgeID = knowledgeID
	s.savedName = file.Filename
	content, err := readMultipartFileContent(file)
	if err != nil {
		return "", err
	}
	s.savedContent = content
	return "stored/" + knowledgeID, nil
}

func newDecryptTestService() (
	*knowledgeService, *createKnowledgeFileRepoStub, *decryptCaptureFileService, *createKnowledgeTaskEnqueuerStub,
) {
	repo := &createKnowledgeFileRepoStub{}
	fileSvc := &decryptCaptureFileService{}
	task := &createKnowledgeTaskEnqueuerStub{}
	return &knowledgeService{
		repo:      repo,
		kbService: &createKnowledgeFileKBServiceStub{kb: &types.KnowledgeBase{ID: "kb-1"}},
		fileSvc:   fileSvc,
		task:      task,
	}, repo, fileSvc, task
}

// decryptOK writes a successful ysai-decryption response with one part.
func decryptOK(w http.ResponseWriter, filename, mediaType, content string) {
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ok": true, "job_id": "j1", "handler_id": "h1", "source_name": "upload",
		"parts": []map[string]any{{
			"name": "body", "visible": true, "media_type": mediaType,
			"filename": filename, "base64": base64Of(content),
		}},
	})
}

func TestCreateKnowledgeFromFile_DecryptsDocxAndStoresPlaintext(t *testing.T) {
	var gotUpload []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f, h, err := r.FormFile("file")
		require.NoError(t, err)
		require.Equal(t, "report.docx", h.Filename)
		gotUpload, _ = io.ReadAll(f)
		decryptOK(w, "report-decrypted.txt", "text/plain", "明文正文")
	}))
	defer srv.Close()
	t.Setenv("DECRYPT_SERVICE_URL", srv.URL)
	t.Setenv("DECRYPT_SERVICE_TOKEN", "tok")

	svc, repo, fileSvc, task := newDecryptTestService()
	knowledge, err := svc.CreateKnowledgeFromFile(
		newCreateKnowledgeFileContext(), "kb-1",
		newMultipartFileHeader(t, "report.docx", "CIPHERTEXT"),
		nil, nil, "", nil, "", nil,
	)

	require.NoError(t, err)
	require.Equal(t, []byte("CIPHERTEXT"), gotUpload)
	require.Equal(t, "report.txt", knowledge.FileName)
	require.Equal(t, "txt", knowledge.FileType)
	require.Equal(t, "report.txt", knowledge.Title)
	require.Equal(t, "report.txt", fileSvc.savedName)
	require.Equal(t, []byte("明文正文"), fileSvc.savedContent)
	sum := md5.Sum([]byte("明文正文"))
	require.Equal(t, hex.EncodeToString(sum[:]), knowledge.FileHash)
	require.Equal(t, int64(len("明文正文")), knowledge.FileSize)
	require.Equal(t, 1, repo.createCalls)
	require.Equal(t, 1, task.calls)
}

func TestCreateKnowledgeFromFile_FolderUploadKeepsFolderAfterDecrypt(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		decryptOK(w, "report-decrypted.txt", "text/plain", "明文")
	}))
	defer srv.Close()
	t.Setenv("DECRYPT_SERVICE_URL", srv.URL)
	t.Setenv("DECRYPT_SERVICE_TOKEN", "tok")

	svc, _, _, _ := newDecryptTestService()
	knowledge, err := svc.CreateKnowledgeFromFile(
		newCreateKnowledgeFileContext(), "kb-1",
		newMultipartFileHeader(t, "report.docx", "CIPHERTEXT"),
		nil, nil, "docs/spec/report.docx", nil, "", nil,
	)

	require.NoError(t, err)
	require.Equal(t, "docs/spec", knowledge.FolderPath)
	require.Equal(t, "report.txt", knowledge.FileName)
}

func TestCreateKnowledgeFromFile_StoresCsvFallbackWithCsvExtension(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		decryptOK(w, "sheet-decrypted.csv", "text/csv", "a,b\n1,2\n")
	}))
	defer srv.Close()
	t.Setenv("DECRYPT_SERVICE_URL", srv.URL)
	t.Setenv("DECRYPT_SERVICE_TOKEN", "tok")

	svc, _, fileSvc, _ := newDecryptTestService()
	knowledge, err := svc.CreateKnowledgeFromFile(
		newCreateKnowledgeFileContext(), "kb-1",
		newMultipartFileHeader(t, "sheet.xls", "CIPHERTEXT"),
		nil, nil, "", nil, "", nil,
	)

	require.NoError(t, err)
	require.Equal(t, "sheet.csv", knowledge.FileName)
	require.Equal(t, "csv", knowledge.FileType)
	require.Equal(t, "sheet.csv", fileSvc.savedName)
}

func TestCreateKnowledgeFromFile_DecryptRejectionCreatesNothing(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok": false, "code": "open_failed", "message": "WPS / Word 都无法打开该文件",
		})
	}))
	defer srv.Close()
	t.Setenv("DECRYPT_SERVICE_URL", srv.URL)
	t.Setenv("DECRYPT_SERVICE_TOKEN", "tok")

	svc, repo, fileSvc, task := newDecryptTestService()
	knowledge, err := svc.CreateKnowledgeFromFile(
		newCreateKnowledgeFileContext(), "kb-1",
		newMultipartFileHeader(t, "report.docx", "CIPHERTEXT"),
		nil, nil, "", nil, "", nil,
	)

	require.Nil(t, knowledge)
	var appErr *werrors.AppError
	require.ErrorAs(t, err, &appErr)
	require.Equal(t, werrors.ErrBadRequest, appErr.Code)
	require.Contains(t, appErr.Message, "open_failed")
	require.Zero(t, repo.createCalls)
	require.Zero(t, fileSvc.saveCalls)
	require.Zero(t, task.calls)
}

func TestCreateKnowledgeFromFile_DecryptUnreachableCreatesNothing(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	url := srv.URL
	srv.Close()
	t.Setenv("DECRYPT_SERVICE_URL", url)
	t.Setenv("DECRYPT_SERVICE_TOKEN", "tok")

	svc, repo, fileSvc, task := newDecryptTestService()
	knowledge, err := svc.CreateKnowledgeFromFile(
		newCreateKnowledgeFileContext(), "kb-1",
		newMultipartFileHeader(t, "report.docx", "CIPHERTEXT"),
		nil, nil, "", nil, "", nil,
	)

	require.Nil(t, knowledge)
	var appErr *werrors.AppError
	require.ErrorAs(t, err, &appErr)
	require.Equal(t, werrors.ErrServiceUnavailable, appErr.Code)
	require.Zero(t, repo.createCalls)
	require.Zero(t, fileSvc.saveCalls)
	require.Zero(t, task.calls)
}

func TestCreateKnowledgeFromFile_SkipsDecryptWhenNotConfigured(t *testing.T) {
	t.Setenv("DECRYPT_SERVICE_URL", "")
	t.Setenv("DECRYPT_SERVICE_TOKEN", "")

	svc, _, fileSvc, _ := newDecryptTestService()
	knowledge, err := svc.CreateKnowledgeFromFile(
		newCreateKnowledgeFileContext(), "kb-1",
		newMultipartFileHeader(t, "report.docx", "CIPHERTEXT"),
		nil, nil, "", nil, "", nil,
	)

	require.NoError(t, err)
	require.Equal(t, "report.docx", knowledge.FileName)
	require.Equal(t, "docx", knowledge.FileType)
	require.Equal(t, []byte("CIPHERTEXT"), fileSvc.savedContent)
}

func TestCreateKnowledgeFromFile_SkipsDecryptForOtherTypes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("decrypt service must not be called for a .md upload")
	}))
	defer srv.Close()
	t.Setenv("DECRYPT_SERVICE_URL", srv.URL)
	t.Setenv("DECRYPT_SERVICE_TOKEN", "tok")

	svc, _, fileSvc, _ := newDecryptTestService()
	knowledge, err := svc.CreateKnowledgeFromFile(
		newCreateKnowledgeFileContext(), "kb-1",
		newMultipartFileHeader(t, "notes.md", "hello"),
		nil, nil, "", nil, "", nil,
	)

	require.NoError(t, err)
	require.Equal(t, "notes.md", knowledge.FileName)
	require.Equal(t, []byte("hello"), fileSvc.savedContent)
}
```

`base64Of` 是测试里的一个小辅助函数，返回 `base64.StdEncoding.EncodeToString([]byte(s))`，写在同一个文件里。

- [ ] **Step 2: 跑测试，确认失败**

```bash
docker run --rm -v "$PWD":/src -v weknora-gomod:/go/pkg/mod -w /src golang:1.26-bookworm go test ./internal/application/service/ -run 'TestCreateKnowledgeFromFile' -v
```

预期：编译失败，`undefined: decryptUploadIfNeeded`。

- [ ] **Step 3: 实现 `internal/application/service/knowledge_create_decrypt.go`**

按 Interfaces 的签名写。实现要点：

- 扩展名集合：xlsx、xlsm、xls、et、docx、doc、wps、pdf。用 `normalizeFileExtension(getFileType(fileName))` 取扩展名。不在集合里直接返回原 `file` 和 `fileName`。
- `cfg := decrypt.FromEnv()`；`!cfg.Configured()` 时记一条 `logger.Warnf`，返回原 `file` 和 `fileName`。
- 用 `readMultipartFileContent(file)`（`knowledge_util.go:93`）读出字节。
- `Meta.UserID` 用 `types.UserIDFromContext(ctx)`；取不到时用租户 ID（`ctx.Value(types.TenantIDContextKey).(uint64)` 转成十进制字符串）。`Meta.RequestID` 用 `types.RequestIDFromContext(ctx)`。`AgentID` 和 `SessionID` 留空。
- 调用 `decrypt.Decrypt(ctx, cfg, fileName, data, meta)`。出错时记 `logger.Errorf`，只记 code 和 message，不记内容，并映射：
  - `KindRejected` → `werrors.NewBadRequestError(fmt.Sprintf("解密失败(%s): %s", e.Code, e.Message))`
  - `KindUnavailable` → `werrors.NewServiceUnavailableError("解密服务不可用，请稍后重试")`
  - `KindAuth` → `werrors.NewInternalServerError("解密服务鉴权或配置异常")`
  - `KindBadResponse` → `werrors.NewInternalServerError("解密服务返回异常")`
  - 其他错误 → `werrors.NewInternalServerError("解密失败")`
- 成功时取 `result.Parts[0]`：`newName := strings.TrimSuffix(fileName, filepath.Ext(fileName)) + filepath.Ext(result.Parts[0].Filename)`，用 `bytesToFileHeader(result.Parts[0].Content, newName)`（`datasource_service.go:2073`，同一个包）重建 `FileHeader`，返回它和 `newName`。

- [ ] **Step 4: 在 `knowledge_create.go` 里插入调用**

在 `isValidFileType(fileName)` 的检查块之后（`knowledge_create.go:87-90` 之后）、`calculateFileHash(file)` 之前插入：

```go
file, fileName, err = decryptUploadIfNeeded(ctx, file, fileName)
if err != nil {
	return nil, err
}
```

- [ ] **Step 5: 跑测试，确认通过**

```bash
docker run --rm -v "$PWD":/src -v weknora-gomod:/go/pkg/mod -w /src golang:1.26-bookworm go test ./internal/application/service/ -run 'TestCreateKnowledgeFromFile' -v
```

预期：全部 PASS。

- [ ] **Step 6: 跑整个 service 包，确认没有回归**

```bash
docker run --rm -v "$PWD":/src -v weknora-gomod:/go/pkg/mod -w /src golang:1.26-bookworm go test ./internal/application/service/ -count=1
```

预期：`ok`。

- [ ] **Step 7: 提交（用户同意后）**

```bash
git add internal/application/service/knowledge_create_decrypt.go internal/application/service/knowledge_create_decrypt_test.go internal/application/service/knowledge_create.go
git commit -m "feat(knowledge): decrypt office and pdf uploads before storing"
```

---

### Task 4: 配置说明

**Files:**
- Modify: `.env.example`

**Interfaces:**
- Consumes: 无。
- Produces: 无。

- [ ] **Step 1: 在 `.env.example` 末尾加三段**

```
# 亿赛通解密服务（ysai-decryption）。URL 和 token 都非空时，xlsx/xlsm/xls/et/docx/doc/wps/pdf 上传会先解密再入库。
# app 容器要能访问这个地址。解密服务默认只绑 127.0.0.1，需要改绑或做转发。
# DECRYPT_SERVICE_URL=http://host.docker.internal:8765
# DECRYPT_SERVICE_TOKEN=
# 解密请求超时（秒），默认 300。解密服务串行，文件夹上传会排队，超时要盖过排队时间。
# DECRYPT_TIMEOUT_SECONDS=300
```

- [ ] **Step 2: 确认写进去了**

```bash
grep -n "DECRYPT_" .env.example
```

预期：三行。

- [ ] **Step 3: 提交（用户同意后）**

```bash
git add .env.example
git commit -m "docs: document decryption service env vars"
```

---

### Task 5: 本机容器验证

**Files:** 不改仓库里的文件。改的是本机的 `WeKnora/.env` 和运行中的容器。

**Interfaces:**
- Consumes: Task 1 跑通的解密服务，Task 3 的代码。
- Produces: 无。

- [ ] **Step 1: 问用户拿两个同意**

开口问，不要自己做：解密服务从 `127.0.0.1` 改绑到 WSL 网卡地址；重建 `WeKnora-app` 容器。用户同意后再继续。

- [ ] **Step 2: 把解密服务改绑到 WSL 网卡地址并重启**

WSL 网卡地址是 Windows 侧 WSL 适配器的地址，只在 WSL 和容器里可达，不暴露到局域网。在 WSL 里取：

```bash
ip route show default | awk '{print $3}'
```

用这个地址替换下面命令里的 `WSL_GATEWAY_IP`，停掉旧进程后重新启动：

```bash
powershell.exe -NoProfile -Command 'Get-Process python -ErrorAction SilentlyContinue | Where-Object { $_.Path -like "D:\Git\.venv\ysai\*" } | Stop-Process -Force'
```

```bash
timeout 20 powershell.exe -NoProfile -Command '
[Console]::OutputEncoding = [System.Text.Encoding]::UTF8
$root = "\\wsl.localhost\Ubuntu\home\hgq\ysai_demo\ysai-agent-llm-wiki\ysai-decryption"
$env:DECRYPT_TOKEN = ((Get-Content "$root\.env" | Where-Object { $_ -match "^DECRYPT_TOKEN=" }) -split "=", 2)[1].Trim().Trim([char]34).Trim([char]39)
$env:DECRYPT_HOST = "WSL_GATEWAY_IP"
$env:DECRYPT_PORT = "8765"
$env:DECRYPT_DATA_DIR = "D:\Git\ysai-decryption-data"
Start-Process -FilePath "D:\Git\.venv\ysai\Scripts\python.exe" -ArgumentList "-m","app" -WorkingDirectory $root -WindowStyle Hidden -RedirectStandardOutput "D:\Git\ysai-decryption.out.log" -RedirectStandardError "D:\Git\ysai-decryption.err.log"
'
```

- [ ] **Step 3: 在 `WeKnora/.env` 末尾写配置**

```
DECRYPT_SERVICE_URL=http://host.docker.internal:8765
DECRYPT_SERVICE_TOKEN=<ysai-decryption/.env 里 DECRYPT_TOKEN 的值>
DECRYPT_TIMEOUT_SECONDS=300
```

token 从 `ysai-decryption/.env` 读，不要打印到终端。

- [ ] **Step 4: 构建 app 镜像并重建容器**

```bash
docker compose config | grep -n "image:.*weknora-app"
docker compose build app
docker compose up -d app
```

预期：`WeKnora-app` 用新镜像重新启动，`curl -sS http://127.0.0.1:8080/health` 返回 `{"status":"ok"}`。回滚办法：`docker images` 里找到原来的 `wechatopenai/weknora-app:main`，重新打标签后 `docker compose up -d app`。

- [ ] **Step 5: 从容器里确认能连到解密服务**

```bash
docker exec WeKnora-app curl -sS -m 5 http://host.docker.internal:8765/healthz
```

预期：返回 `{"status":"ok",...,"platform":"windows"}`。连不上时检查 Windows 防火墙和 `DECRYPT_HOST`。

- [ ] **Step 6: 传一个加密文件，让用户看结果**

请用户在浏览器打开 `http://localhost`，进知识库，上传 `D:\工作文档\抖音分析-本地推-竞品.xlsx`。一起确认：

- 文档列表里文件名是 `抖音分析-本地推-竞品.xlsx`，解析状态是成功。
- 下载和预览打开的是明文。
- 问答能检索到表格里的内容。

手边有加密的 `.xlsm` 时一并传一次，确认 xlsm 也能解析。

- [ ] **Step 7: 传一个文件夹**

请用户上传一个含加密文档的文件夹。确认目录结构保留，扩展名变成明文的扩展名，解密失败的文件在上传面板里显示失败原因，其余文件正常入库。
