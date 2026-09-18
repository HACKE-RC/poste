import assert from 'node:assert/strict';
import { mkdtempSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import test from 'node:test';
import { arrayAfter, originalFunction, render } from './logto.mjs';

test('literal extraction respects quoted brackets and rejects missing selection', () => {
  const source = "key: 'templates', defaultValue: [{content:'[nested] \\' quote', subject:'a'}, {content:'b'}], trailing:1";
  assert.equal(arrayAfter(source, "key: 'templates'"), "[{content:'[nested] \\' quote', subject:'a'}, {content:'b'}]");
  assert.throws(() => arrayAfter('defaultValue: []', "key: 'templates'"), /Missing/);
  assert.throws(() => arrayAfter("key: 'templates', defaultValue:[", "key: 'templates'"), /Unclosed/);
});

test('renderer executes extracted source helper and preserves plain content type', () => {
  const directory = mkdtempSync(join(tmpdir(), 'provider-native-'));
  const source = join(directory, 'source.ts'), helpers = join(directory, 'helpers.ts');
  writeFileSync(source, "key: 'templates', defaultValue:[{usageType:'Chosen', subject:'subject',content:'<b>untouched</b>',contentType:'text/plain'}]");
  // Deliberately distinct semantics prove the renderer runs source functions,
  // rather than an independently authored placeholder replacement algorithm.
  writeFileSync(helpers, "export const getValue = (data: Record<string,string>, key: string): string => {\nreturn data[key];\n};\nexport const replaceSendMessageHandlebars = (text: string, data: Record<string,string>): string => {\nreturn getValue(data,'prefix') + text;\n};\n");
  const result = render({source, helpers, name:'Chosen', data:{prefix:'retained:'}});
  assert.deepEqual(result, {subject:'retained:subject',body:'retained:<b>untouched</b>',html:''});
  assert.throws(() => render({source, helpers, name:'Missing', data:{}}), /Missing/);
  assert.throws(() => originalFunction('export const absent = 1;', 'getValue'), /Missing/);
});
