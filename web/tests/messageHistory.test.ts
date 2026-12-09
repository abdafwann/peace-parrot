import { strict as assert } from 'node:assert'
import { test } from 'node:test'
import { mergeMessageHistory } from '../src/utils/messageHistory.ts'

test('keeps messages received during the history request without duplicating IDs', () => {
  const history = [{ id: 'old' }, { id: 'same' }]
  const live = [{ id: 'same' }, { id: 'new' }]
  assert.deepEqual(mergeMessageHistory(history, live), [{ id: 'old' }, { id: 'same' }, { id: 'new' }])
})
