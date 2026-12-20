import test from 'node:test'
import assert from 'node:assert/strict'
import { initialSkinlibKeyword } from './skinlibQuery.js'

test('reads q from the search string and trims it like the server prerender', () => {
  assert.equal(initialSkinlibKeyword('?q=cats'), 'cats')
  assert.equal(initialSkinlibKeyword('?hl=en&q=%E5%A4%9C%E8%A1%8C%E8%80%85'), '夜行者')
  assert.equal(initialSkinlibKeyword('?q=+hero+cape+'), 'hero cape')
  assert.equal(initialSkinlibKeyword('?q='), '')
  assert.equal(initialSkinlibKeyword('?hl=en'), '')
  assert.equal(initialSkinlibKeyword(''), '')
  assert.equal(initialSkinlibKeyword(null), '')
})
