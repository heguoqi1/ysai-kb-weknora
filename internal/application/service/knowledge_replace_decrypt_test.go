package service

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	werrors "github.com/Tencent/WeKnora/internal/errors"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReplaceKnowledgeFileDecryptsAndStoresPlaintext(t *testing.T) {
	var gotUpload []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f, fh, err := r.FormFile("file")
		require.NoError(t, err)
		require.Equal(t, "report.docx", fh.Filename)
		gotUpload, _ = io.ReadAll(f)
		decryptOK(w, "report-decrypted.txt", "text/plain", "明文正文")
	}))
	defer srv.Close()
	t.Setenv("DECRYPT_SERVICE_URL", srv.URL)
	t.Setenv("DECRYPT_SERVICE_TOKEN", "tok")

	h := newReplaceFileHarness(t)
	got, err := h.replaceNamed(t, "CIPHERTEXT", "report.docx", "", nil)

	require.NoError(t, err)
	require.Equal(t, h.original.ID, got.ID)
	require.Equal(t, []byte("CIPHERTEXT"), gotUpload)
	assert.Equal(t, "report.txt", h.store.savedName)
	assert.Equal(t, []byte("明文正文"), h.store.savedContent)
	row := h.repo.row
	assert.Equal(t, "report.txt", row.FileName)
	assert.Equal(t, "txt", row.FileType)
	assert.Equal(t, "report.txt", row.Title, "a title that mirrored the old file name follows the new one")
	assert.Equal(t, "notes", row.FolderPath)
	assert.Equal(t, md5Hex("明文正文"), row.FileHash)
	assert.Equal(t, int64(len("明文正文")), row.FileSize)
}

func TestReplaceKnowledgeFileDecryptCsvFallbackChangesType(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		decryptOK(w, "sheet-decrypted.csv", "text/csv", "a,b\n1,2\n")
	}))
	defer srv.Close()
	t.Setenv("DECRYPT_SERVICE_URL", srv.URL)
	t.Setenv("DECRYPT_SERVICE_TOKEN", "tok")

	h := newReplaceFileHarness(t)
	_, err := h.replaceNamed(t, "CIPHERTEXT", "sheet.xls", "", nil)

	require.NoError(t, err)
	assert.Equal(t, "sheet.csv", h.repo.row.FileName)
	assert.Equal(t, "csv", h.repo.row.FileType)
	assert.Equal(t, "sheet.csv", h.store.savedName)
}

func TestReplaceKnowledgeFileDecryptRejectionLeavesKnowledgeUntouched(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok": false, "code": "open_failed", "message": "WPS / Word 都无法打开该文件",
		})
	}))
	defer srv.Close()
	t.Setenv("DECRYPT_SERVICE_URL", srv.URL)
	t.Setenv("DECRYPT_SERVICE_TOKEN", "tok")

	h := newReplaceFileHarness(t)
	got, err := h.replaceNamed(t, "CIPHERTEXT", "report.docx", "", nil)

	require.Nil(t, got)
	var appErr *werrors.AppError
	require.ErrorAs(t, err, &appErr)
	require.Equal(t, werrors.ErrBadRequest, appErr.Code)
	assert.Zero(t, h.store.saved)
	assert.Empty(t, h.events, "nothing is saved or dequeued before decryption succeeds")
	assert.Equal(t, h.original, h.repo.row)
}

func TestReplaceKnowledgeFileUnchangedPlaintextIsDuplicate(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		decryptOK(w, "report-decrypted.txt", "text/plain", replaceFileOldContent)
	}))
	defer srv.Close()
	t.Setenv("DECRYPT_SERVICE_URL", srv.URL)
	t.Setenv("DECRYPT_SERVICE_TOKEN", "tok")

	h := newReplaceFileHarness(t)
	h.original.Title, h.original.FileName, h.original.FileType = "report.txt", "report.txt", "txt"
	h.repo.row = h.original
	got, err := h.replaceNamed(t, "CIPHERTEXT", "report.docx", "", nil)

	var dupErr *types.DuplicateKnowledgeError
	require.ErrorAs(t, err, &dupErr)
	require.Equal(t, h.original.ID, got.ID)
	assert.Zero(t, h.store.saved)
	assert.Empty(t, h.events)
	assert.Equal(t, h.original, h.repo.row)
}

func TestReplaceKnowledgeFileSkipsDecryptForMarkdown(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("decrypt service must not be called for a .md replacement")
	}))
	defer srv.Close()
	t.Setenv("DECRYPT_SERVICE_URL", srv.URL)
	t.Setenv("DECRYPT_SERVICE_TOKEN", "tok")

	h := newReplaceFileHarness(t)
	_, err := h.replaceNamed(t, "# v2", "a.md", "", nil)

	require.NoError(t, err)
	assert.Equal(t, []byte("# v2"), h.store.savedContent)
}
