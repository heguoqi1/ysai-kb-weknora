package repository

import (
	"context"
	"testing"
	"time"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestUpdateKnowledgeSourceColumnsGuardsOwnershipNotProgress(t *testing.T) {
	marker := func(operation, phase string) types.JSON {
		return types.JSON(`{"k":"v","_knowledge_transfer":{"operation":"` + operation + `","phase":"` + phase + `"}}`)
	}
	cases := []struct {
		name   string
		change map[string]interface{}
		want   bool
	}{
		{"unchanged", nil, true},
		{"parse progress", map[string]interface{}{
			"parse_status": types.ParseStatusProcessing, "updated_at": time.Now().Add(time.Minute),
		}, true},
		{"null metadata", map[string]interface{}{"metadata": nil}, true},
		{"finished move", map[string]interface{}{"metadata": marker("move", "done")}, true},
		{"clone marker", map[string]interface{}{"metadata": marker("clone", "moving")}, true},
		{"moving", map[string]interface{}{"metadata": marker("move", "moving")}, false},
		{"moved", map[string]interface{}{"knowledge_base_id": "kb-2"}, false},
		{"other tenant", map[string]interface{}{"tenant_id": 8}, false},
		{"deleting", map[string]interface{}{"parse_status": types.ParseStatusDeleting}, false},
		{"deleted", map[string]interface{}{"deleted_at": time.Now()}, false},
		{"replaced", map[string]interface{}{"file_path": "other.md"}, false},
	}
	forWikiProgressDialects(t, func(t *testing.T, db *gorm.DB) {
		jsonType := map[string]string{"sqlite": "TEXT", "postgres": "JSONB"}[db.Name()]
		require.NoError(t, db.Exec("ALTER TABLE knowledges ADD COLUMN metadata "+jsonType).Error)
		require.NoError(t, db.Exec("ALTER TABLE knowledges ADD COLUMN file_path TEXT").Error)
		repo := NewKnowledgeRepository(db)
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				expected := &types.Knowledge{ID: tc.name, TenantID: 7, KnowledgeBaseID: "kb-1", FilePath: "old.md"}
				require.NoError(t, db.Table("knowledges").Create(map[string]interface{}{
					"id": expected.ID, "tenant_id": 7, "knowledge_base_id": "kb-1", "file_path": "old.md",
					"parse_status": types.ParseStatusPending, "metadata": types.JSON(`{"k":"v"}`),
				}).Error)
				path := "old.md"
				if tc.change != nil {
					require.NoError(t, db.Table("knowledges").Where("id = ?", tc.name).Updates(tc.change).Error)
					if changed, ok := tc.change["file_path"].(string); ok {
						path = changed
					}
				}

				updated, err := repo.UpdateKnowledgeSourceColumns(context.Background(), expected,
					map[string]interface{}{"file_path": "new.md"})

				require.NoError(t, err)
				require.Equal(t, tc.want, updated)
				if tc.want {
					path = "new.md"
				}
				var stored string
				require.NoError(t, db.Table("knowledges").Where("id = ?", tc.name).Pluck("file_path", &stored).Error)
				require.Equal(t, path, stored)
			})
		}
	})
}
