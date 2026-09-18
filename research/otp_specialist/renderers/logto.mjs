// Extract untouched upstream SMTP defaults and execute its original helpers.
import { readFileSync } from 'node:fs';
import { stripTypeScriptTypes } from 'node:module';
import { createInterface } from 'node:readline';
import { pathToFileURL } from 'node:url';
import vm from 'node:vm';

export function arrayAfter(source, marker) {
  const markerIndex = source.indexOf(marker);
  if (markerIndex < 0 || source.indexOf(marker, markerIndex + 1) >= 0) {
    throw new Error('Missing or duplicated selected metadata field');
  }
  const field = source.indexOf('defaultValue:', markerIndex);
  const start = source.indexOf('[', field);
  if (field < 0 || start < 0) throw new Error('Missing default template array');
  let depth = 0, quote = null, escape = false, lineComment = false, blockComment = false;
  for (let index = start; index < source.length; index++) {
    const char = source[index], next = source[index + 1];
    if (lineComment) { if (char === '\n') lineComment = false; continue; }
    if (blockComment) { if (char === '*' && next === '/') { blockComment = false; index++; } continue; }
    if (quote) {
      if (escape) escape = false;
      else if (char === '\\') escape = true;
      else if (char === quote) quote = null;
      continue;
    }
    if (char === '/' && next === '/') { lineComment = true; index++; continue; }
    if (char === '/' && next === '*') { blockComment = true; index++; continue; }
    if (char === "'" || char === '"' || char === '`') { quote = char; continue; }
    if (char === '[') depth++;
    if (char === ']' && --depth === 0) return source.slice(start, index + 1);
  }
  throw new Error('Unclosed source template array');
}

export function originalFunction(source, name) {
  // These pinned declarations have top-level `};` terminators. Unexpected
  // upstream syntax is unsupported instead of falling back to rewritten code.
  const expression = new RegExp(`^export const ${name} = [\\s\\S]*?^};`, 'm');
  const matches = source.match(expression);
  if (!matches) throw new Error(`Missing original helper ${name}`);
  return matches[0].replace(/^export /, '');
}

export function render(request) {
  const metadata = readFileSync(request.source, 'utf8');
  const helperSource = readFileSync(request.helpers, 'utf8');
  const literal = arrayAfter(metadata, "key: 'templates'");
  const context = vm.createContext({ payload: request.data });
  const templates = vm.runInContext(`(${literal})`, context, { timeout: 100 });
  if (!Array.isArray(templates) || templates.some((item) =>
      !item || ['usageType', 'subject', 'content', 'contentType'].some((key) => typeof item[key] !== 'string'))) {
    throw new Error('Unexpected upstream default-template schema');
  }
  const selected = templates.filter((item) => item.usageType === request.name);
  if (selected.length !== 1) throw new Error('Missing or ambiguous selected source template');
  const original = ['getValue', 'replaceSendMessageHandlebars'].map((name) => originalFunction(helperSource, name)).join('\n');
  const executable = stripTypeScriptTypes(original, { mode: 'strip' });
  context.selected = selected[0];
  const result = vm.runInContext(`${executable}\n({subject:replaceSendMessageHandlebars(selected.subject,payload),content:replaceSendMessageHandlebars(selected.content,payload)})`, context, { timeout: 100 });
  if (!['text/plain', 'text/html'].includes(selected[0].contentType)) throw new Error('Unsupported native content type');
  return { subject: result.subject, body: selected[0].contentType === 'text/plain' ? result.content : '',
    html: selected[0].contentType === 'text/html' ? result.content : '' };
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  for await (const line of createInterface({ input: process.stdin, crlfDelay: Infinity })) {
    try { process.stdout.write(`${JSON.stringify(render(JSON.parse(line)))}\n`); }
    catch (error) { process.stdout.write(`${JSON.stringify({ error: String(error.message) })}\n`); }
  }
}
