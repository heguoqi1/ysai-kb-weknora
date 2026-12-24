package router

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Tencent/WeKnora/internal/config"
	"github.com/Tencent/WeKnora/internal/handler"
	"github.com/Tencent/WeKnora/internal/middleware"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type replaceFileRouteKnowledge struct {
	reparseRouteKnowledge
	replacedIDs []string
	fileNames   []string
}

func (s *replaceFileRouteKnowledge) ReplaceKnowledgeFile(
	ctx context.Context, id string, file *multipart.FileHeader, _ string, _ map[string]string,
) (*types.Knowledge, error) {
	s.replacedIDs = append(s.replacedIDs, id)
	s.fileNames = append(s.fileNames, file.Filename)
	return s.GetKnowledgeByIDOnly(ctx, id)
}

func TestKnowledgeReplaceFileRoute(t *testing.T) {
	cases := []struct {
		name   string
		role   types.TenantRole
		status int
	}{
		{name: "contributor_owner", role: types.TenantRoleContributor, status: http.StatusOK},
		{name: "viewer", role: types.TenantRoleViewer, status: http.StatusForbidden},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			enabled := true
			cfg := &config.Config{Tenant: &config.TenantConfig{EnableRBAC: &enabled}}
			kg, kb, queue := &replaceFileRouteKnowledge{}, &reparseRouteKB{}, &reparseRouteQueue{}
			h := handler.NewKnowledgeHandler(cfg, kg, kb, nil, nil, nil, nil, nil, queue, nil, nil)
			kbHandler := handler.NewKnowledgeBaseHandler(cfg, kb, kg, nil, nil, queue, nil, nil, nil, nil, nil)
			guards := newRBACGuards(cfg, kbHandler, nil, h, nil, nil, kb, kg, nil, nil, nil)
			r := gin.New()
			r.Use(middleware.ErrorHandler(), func(c *gin.Context) {
				ctx := types.WithCaller(c.Request.Context(), types.Caller{TenantID: 7, UserID: "user", Role: tc.role})
				c.Request = c.Request.WithContext(types.WithExecutionTenant(ctx, 7))
				c.Set(types.TenantIDContextKey.String(), uint64(7))
				c.Next()
			})
			v1 := r.Group("/api/v1", guards.apiKeyAuthorizer.Middleware())
			RegisterKnowledgeRoutes(v1, h, guards)

			var body bytes.Buffer
			writer := multipart.NewWriter(&body)
			part, err := writer.CreateFormFile("file", "v2.md")
			require.NoError(t, err)
			_, err = part.Write([]byte("# v2"))
			require.NoError(t, err)
			require.NoError(t, writer.Close())
			req := httptest.NewRequest(http.MethodPut, "/api/v1/knowledge/doc/file", &body)
			req.Header.Set("Content-Type", writer.FormDataContentType())
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)

			require.Equal(t, tc.status, w.Code, "body=%s", w.Body.String())
			if tc.status == http.StatusOK {
				require.Equal(t, []string{"doc"}, kg.replacedIDs)
				require.Equal(t, []string{"v2.md"}, kg.fileNames)
			} else {
				require.Empty(t, kg.replacedIDs)
			}
		})
	}
}
