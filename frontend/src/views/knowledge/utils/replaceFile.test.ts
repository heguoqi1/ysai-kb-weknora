import assert from 'node:assert/strict';
import test from 'node:test';
import { canReplaceKnowledgeFile, isUnchangedReplacement } from './replaceFile.ts';

const file = { type: 'file', parse_status: 'completed', metadata: {} };

test('uploaded file documents can be replaced by users who may mutate knowledge', () => {
  assert.equal(canReplaceKnowledgeFile(file, true), true);
  assert.equal(canReplaceKnowledgeFile({ ...file, metadata: null }, true), true);
  assert.equal(canReplaceKnowledgeFile({ ...file, metadata: undefined }, true), true);
  assert.equal(canReplaceKnowledgeFile({ ...file, parse_status: 'processing' }, true), true);
});

test('replacement is hidden without write access', () => {
  assert.equal(canReplaceKnowledgeFile(file, false), false);
});

test('only file documents can be replaced', () => {
  for (const type of ['manual', 'url', 'faq', undefined]) {
    assert.equal(canReplaceKnowledgeFile({ ...file, type }, true), false, String(type));
  }
});

test('data source documents and documents being deleted cannot be replaced', () => {
  assert.equal(canReplaceKnowledgeFile({ ...file, metadata: { datasource_id: 'ds-1' } }, true), false);
  assert.equal(canReplaceKnowledgeFile({ ...file, parse_status: 'deleting' }, true), false);
});

test('a duplicate_file rejection means the content did not change', () => {
  assert.equal(isUnchangedReplacement({ status: 409, code: 'duplicate_file' }), true);
  assert.equal(isUnchangedReplacement({ status: 400, message: 'bad' }), false);
  assert.equal(isUnchangedReplacement(undefined), false);
});
