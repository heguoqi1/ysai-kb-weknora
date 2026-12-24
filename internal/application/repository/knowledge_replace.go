package repository

import (
	"context"
	"fmt"

	"github.com/Tencent/WeKnora/internal/types"
	"gorm.io/gorm"
)

// ReplaceKnowledge keeps the previous row live if inserting its replacement
// fails. No file, index, queue or other remote operation runs in this transaction.
func (r *knowledgeRepository) ReplaceKnowledge(
	ctx context.Context, before, after *types.Knowledge, tagIDs []string,
) error {
	if before == nil || after == nil || before.ID == "" || after.ID == "" || before.ID == after.ID ||
		before.TenantID != after.TenantID || before.KnowledgeBaseID != after.KnowledgeBaseID {
		return fmt.Errorf("invalid knowledge replacement")
	}
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// The primary-key lookup locks only the source row. Comparing the snapshot
		// prevents a second sync from replacing a row another writer has retired
		// or changed while this sync was preparing its replacement.
		result := tx.Where("id = ? AND tenant_id = ? AND knowledge_base_id = ? AND updated_at = ?",
			before.ID, before.TenantID, before.KnowledgeBaseID, before.UpdatedAt).
			Delete(&types.Knowledge{})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return fmt.Errorf("knowledge changed during replacement: %s", before.ID)
		}
		repo := &knowledgeRepository{db: tx}
		if err := repo.CreateKnowledge(ctx, after); err != nil {
			return err
		}
		if len(tagIDs) > 0 {
			return repo.SetKnowledgeTags(ctx, after.ID, tagIDs)
		}
		return nil
	})
}

// UpdateKnowledgeSourceColumns deliberately ignores updated_at and progress
// states: a running parse changes both without affecting source ownership.
func (r *knowledgeRepository) UpdateKnowledgeSourceColumns(
	ctx context.Context, expected *types.Knowledge, values map[string]interface{},
) (bool, error) {
	if expected == nil || expected.ID == "" || expected.TenantID == 0 || expected.KnowledgeBaseID == "" ||
		len(values) == 0 {
		return false, fmt.Errorf("invalid knowledge source update")
	}
	result := r.db.WithContext(ctx).Model(&types.Knowledge{}).
		Where("id = ? AND tenant_id = ? AND knowledge_base_id = ? AND file_path = ? AND parse_status <> ?",
			expected.ID, expected.TenantID, expected.KnowledgeBaseID, expected.FilePath, types.ParseStatusDeleting).
		Where(notMovingKnowledgeSQL(r.db)).
		Updates(values)
	return result.RowsAffected > 0, result.Error
}

// notMovingKnowledgeSQL is access.RejectMovingKnowledge as a predicate. A
// finished move keeps its marker, so the phase has to be checked as well.
func notMovingKnowledgeSQL(db *gorm.DB) string {
	field := func(name string) string {
		if db.Name() == "sqlite" {
			// types.JSON is bound as a BLOB, which json_extract may not read.
			return "COALESCE(json_extract(CAST(metadata AS TEXT), '$." +
				types.KnowledgeTransferMetadataKey + "." + name + "'), '')"
		}
		return "COALESCE(metadata->'" + types.KnowledgeTransferMetadataKey + "'->>'" + name + "', '')"
	}
	return "NOT (" + field("operation") + " = 'move' AND " + field("phase") + " = 'moving')"
}
