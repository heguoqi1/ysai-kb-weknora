package service

import (
	"context"
	"crypto/md5"
	"encoding/base64"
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

func base64Of(s string) string {
	return base64.StdEncoding.EncodeToString([]byte(s))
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
