import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'
import { parse } from 'vue/compiler-sfc'

test('user management no longer mounts create-user or reset-password dialogs', () => {
  const source = readFileSync(new URL('./UserManagement.vue', import.meta.url), 'utf8')
  const { descriptor } = parse(source)
  const template = descriptor.template?.content ?? ''
  assert.doesNotMatch(template, /CreateUserDialog/)
  assert.doesNotMatch(template, /ResetPasswordDialog/)
  assert.doesNotMatch(template, /resetPassword/)
  assert.doesNotMatch(source, /from '\.\/CreateUserDialog\.vue'/)
  assert.doesNotMatch(source, /from '\.\/ResetPasswordDialog\.vue'/)
})
