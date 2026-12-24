package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	werrors "github.com/Tencent/WeKnora/internal/errors"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	"github.com/stretchr/testify/require"
)

type replaceFileKnowledgeService struct {
	interfaces.KnowledgeService
	row      *types.Knowledge
	result   *types.Knowledge
	err      error
	calls    int
	fileName string
}

func (s *replaceFileKnowledgeService) GetKnowledgeByIDOnly(context.Context, string) (*types.Knowledge, error) {
	return s.row, nil
}

func (s *replaceFileKnowledgeService) ReplaceKnowledgeFile(
	_ context.Context, _ string, file *multipart.FileHeader, _ string, _ map[string]string,
) (*types.Knowledge, error) {
	s.calls++
	s.fileName = file.Filename
	return s.result, s.err
}

func replaceFileDoc() *types.Knowledge {
	return &types.Knowledge{ID: "doc", TenantID: 7, KnowledgeBaseID: "kb", Type: "file", FileName: "a.md"}
}

func serveReplaceFile(
	t *testing.T, kg *replaceFileKnowledgeService, filename string, content []byte,
) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	h := &KnowledgeHandler{kgService: kg, kbService: transferHandlerKB()}
	r := documentHandlerRouter()
	r.PUT("/knowledge/:id/file", h.ReplaceKnowledgeFile)

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	if filename != "" {
		part, err := writer.CreateFormFile("file", filename)
		require.NoError(t, err)
		_, err = part.Write(content)
		require.NoError(t, err)
	}
	require.NoError(t, writer.Close())
	req := httptest.NewRequest(http.MethodPut, "/knowledge/doc/file", &body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	var decoded map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &decoded), w.Body.String())
	return w, decoded
}

func TestReplaceKnowledgeFileReturnsReplacedKnowledge(t *testing.T) {
	result := replaceFileDoc()
	result.FileName = "b.md"
	result.ParseStatus = types.ParseStatusPending
	kg := &replaceFileKnowledgeService{row: replaceFileDoc(), result: result}

	w, body := serveReplaceFile(t, kg, "b.md", []byte("# v2"))

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, 1, kg.calls)
	require.Equal(t, "b.md", kg.fileName)
	data := body["data"].(map[string]any)
	require.Equal(t, "doc", data["id"])
	require.Equal(t, "b.md", data["file_name"])
}

func TestReplaceKnowledgeFileUnchangedContentIsConflict(t *testing.T) {
	row := replaceFileDoc()
	kg := &replaceFileKnowledgeService{row: row, result: row, err: types.NewDuplicateFileError(row)}

	w, body := serveReplaceFile(t, kg, "a.md", []byte("same"))

	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	require.Equal(t, "duplicate_file", body["code"])
	require.Equal(t, "doc", body["data"].(map[string]any)["id"])
}

func TestReplaceKnowledgeFileRejectsDataSourceDocument(t *testing.T) {
	row := replaceFileDoc()
	row.Metadata = types.JSON(`{"datasource_id":"ds-1","external_id":"x"}`)
	kg := &replaceFileKnowledgeService{row: row}

	w, _ := serveReplaceFile(t, kg, "a.md", []byte("# v2"))

	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "数据源")
	require.Zero(t, kg.calls)
}

func TestReplaceKnowledgeFileForwardsServiceAppError(t *testing.T) {
	kg := &replaceFileKnowledgeService{
		row: replaceFileDoc(),
		err: werrors.NewBadRequestError("only file knowledge can have its file replaced"),
	}

	w, _ := serveReplaceFile(t, kg, "a.md", []byte("# v2"))

	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "only file knowledge")
}

func TestReplaceKnowledgeFileRequiresFile(t *testing.T) {
	kg := &replaceFileKnowledgeService{row: replaceFileDoc()}

	w, _ := serveReplaceFile(t, kg, "", nil)

	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	require.Zero(t, kg.calls)
}

func TestReplaceKnowledgeFileRejectsOversizeFile(t *testing.T) {
	t.Setenv("MAX_FILE_SIZE_MB", "1")
	kg := &replaceFileKnowledgeService{row: replaceFileDoc()}

	w, _ := serveReplaceFile(t, kg, "big.md", []byte(strings.Repeat("a", 2*1024*1024)))

	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "1MB")
	require.Zero(t, kg.calls)
}
