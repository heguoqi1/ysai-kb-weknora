export interface ReplaceableKnowledge {
  type?: string;
  parse_status?: string;
  metadata?: Record<string, unknown> | null;
}

// Data source documents are excluded: the next sync would overwrite a manual replacement.
export function canReplaceKnowledgeFile(item: ReplaceableKnowledge, canMutateKnowledge: boolean): boolean {
  if (!canMutateKnowledge || item.type !== 'file' || item.parse_status === 'deleting') return false;
  const dataSourceId = item.metadata?.datasource_id;
  return dataSourceId === undefined || dataSourceId === null || dataSourceId === '';
}

export function isUnchangedReplacement(error: unknown): boolean {
  return (error as { code?: unknown } | null | undefined)?.code === 'duplicate_file';
}
