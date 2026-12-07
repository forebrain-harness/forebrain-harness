// Regenerates the model capability snapshot embedded in
// plans/434-vscode-add-model-redesign-prototype.html from assets/models.json.
//
//   node plans/440-model-catalog-snapshot.cjs           # rewrite the block
//   node plans/440-model-catalog-snapshot.cjs --check   # verify only, never writes
//
// The block is one line of JSON between the two markers, so the prototype stays
// one file with no network and no build step. Running it again on an unchanged
// assets/models.json rewrites the same bytes: the generated date only moves
// when the source SHA-256 does.
'use strict';

const crypto = require('node:crypto');
const fs = require('node:fs');
const path = require('node:path');

const root = process.env.FOREBRAIN_REPO || path.resolve(__dirname, '..');
const modelsPath = path.join(root, 'assets', 'models.json');
const htmlPath = path.join(root, 'plans', '434-vscode-add-model-redesign-prototype.html');

const START = '<!-- model-catalog:start -->';
const END = '<!-- model-catalog:end -->';
const MAIN_SCRIPT = /^<script>$/gm;
const COMMENT = /<!-- source assets\/models\.json sha256=([0-9a-f]{64}) generated=(\d{4}-\d{2}-\d{2}) -->/;
const DATA = /<script type="application\/json" id="model-catalog">([\s\S]*?)<\/script>/;

// The vocabularies the prototype knows how to draw. A catalog word outside
// them is a structure change, not a value to pass through silently.
const INPUT_MODALITIES = ['audio', 'image', 'pdf', 'text', 'video'];
const EFFORT_VALUES = ['none', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max'];

function fail(message) {
  console.error(message);
  process.exit(1);
}

function countOf(haystack, needle) {
  let count = 0;
  let at = haystack.indexOf(needle);
  while (at !== -1) {
    count += 1;
    at = haystack.indexOf(needle, at + needle.length);
  }
  return count;
}

/** [inputModalities, reasoning, effortValuesOrNull, context, outputOrNull]. */
function tupleProblem(id, tuple) {
  if (!Array.isArray(tuple) || tuple.length !== 5) return `${id}: a tuple must have five fields`;
  const [input, reasoning, efforts, context, output] = tuple;
  const problems = [];
  if (!Array.isArray(input) || input.some((kind) => !INPUT_MODALITIES.includes(kind))) {
    problems.push(`input modalities ${JSON.stringify(input)}`);
  }
  if (typeof reasoning !== 'boolean') problems.push(`reasoning ${JSON.stringify(reasoning)}`);
  if (efforts !== null && (!Array.isArray(efforts) || efforts.some((level) => !EFFORT_VALUES.includes(level)))) {
    problems.push(`effort values ${JSON.stringify(efforts)}`);
  }
  if (!Number.isInteger(context) || context < 0) problems.push(`context ${JSON.stringify(context)}`);
  if (output !== null && (!Number.isInteger(output) || output < 0)) problems.push(`output ${JSON.stringify(output)}`);
  return problems.length ? `${id}: ${problems.join(', ')}` : '';
}

function buildSnapshot(raw) {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) {
    fail('assets/models.json must be an object keyed by catalog id');
  }
  const snapshot = {};
  const broken = [];
  for (const [id, entry] of Object.entries(raw)) {
    const model = entry ?? {};
    const effortOption = (model.reasoning_options ?? []).find((option) => option && option.type === 'effort');
    // A toggle (reasons or does not) is the off switch: where the entry also
    // names levels, 「关闭」 leads them, the way the runtime reads it (plan 449).
    const toggle = (model.reasoning_options ?? []).some((option) => option && option.type === 'toggle');
    const tuple = [
      model.modalities?.input,
      model.reasoning,
      effortOption ? [...new Set([...(toggle ? ['none'] : []), ...(effortOption.values ?? [])])] : null,
      model.limit?.context,
      model.limit?.output ?? null,
    ];
    const problem = tupleProblem(id, tuple);
    if (problem) broken.push(problem);
    snapshot[id] = tuple;
  }
  if (broken.length) {
    fail(`refusing to write, ${broken.length} catalog entries are unusable:\n${broken.slice(0, 10).join('\n')}`);
  }
  return snapshot;
}

function serialize(snapshot) {
  const json = JSON.stringify(snapshot);
  if (/<\/script/i.test(json)) fail('refusing to write: the snapshot would close its own data block');
  return json;
}

/** Key order must not decide equality, values must. */
function stable(value) {
  if (Array.isArray(value)) return value.map(stable);
  if (value && typeof value === 'object') {
    const sorted = {};
    for (const key of Object.keys(value).sort()) sorted[key] = stable(value[key]);
    return sorted;
  }
  return value;
}

const sameSnapshot = (left, right) => JSON.stringify(stable(left)) === JSON.stringify(stable(right));

function readBlock(html) {
  const starts = countOf(html, START);
  const ends = countOf(html, END);
  if (starts === 0 && ends === 0) return { present: false };
  if (starts !== 1 || ends !== 1) {
    fail(`refusing to touch the page: ${starts} start and ${ends} end markers`);
  }
  const from = html.indexOf(START) + START.length;
  const to = html.indexOf(END);
  if (to < from) fail('refusing to touch the page: the end marker comes before the start marker');
  const region = html.slice(from, to);
  const data = region.match(DATA);
  if (!data) fail('the model-catalog block has no <script type="application/json" id="model-catalog"> line');
  let snapshot;
  try {
    snapshot = JSON.parse(data[1]);
  } catch (error) {
    fail(`the embedded snapshot is not JSON: ${error.message}`);
  }
  const comment = region.match(COMMENT);
  return {
    present: true,
    snapshot,
    sha: comment ? comment[1] : '',
    date: comment ? comment[2] : '',
  };
}

const checkOnly = process.argv.includes('--check');
const source = fs.readFileSync(modelsPath);
const sha = crypto.createHash('sha256').update(source).digest('hex');
const snapshot = buildSnapshot(JSON.parse(source.toString('utf8')));
const json = serialize(snapshot);
const count = Object.keys(snapshot).length;

let html = fs.readFileSync(htmlPath, 'utf8');
const block = readBlock(html);

if (checkOnly) {
  if (!block.present) {
    fail('no model-catalog block: run `node plans/440-model-catalog-snapshot.cjs` to create it');
  }
  if (!sameSnapshot(block.snapshot, snapshot)) {
    fail('the embedded snapshot does not match assets/models.json');
  }
  if (block.sha !== sha) {
    fail(`the block records sha256 ${block.sha || '(none)'} but assets/models.json is ${sha}`);
  }
  console.log(`${count} models`);
  process.exit(0);
}

if (!block.present) {
  // No markers at all: create the pair and an empty block before the main
  // script, then fill it through the same replace path as every later run.
  const mains = html.match(MAIN_SCRIPT) ?? [];
  if (mains.length !== 1) fail(`expected exactly one main <script> line, found ${mains.length}`);
  const at = html.search(MAIN_SCRIPT);
  html = `${html.slice(0, at)}${START}\n${END}\n${html.slice(at)}`;
}
if (countOf(html, START) !== 1 || countOf(html, END) !== 1) {
  fail('refusing to touch the page: the markers are not a single pair');
}
const date = block.present && block.sha === sha && block.date
  ? block.date
  : new Date().toISOString().slice(0, 10);
const region = `\n<!-- source assets/models.json sha256=${sha} generated=${date} -->\n`
  + `<script type="application/json" id="model-catalog">${json}</script>\n`;
const from = html.indexOf(START) + START.length;
const to = html.indexOf(END);
fs.writeFileSync(htmlPath, html.slice(0, from) + region + html.slice(to));

const written = readBlock(fs.readFileSync(htmlPath, 'utf8'));
if (!sameSnapshot(written.snapshot, snapshot) || written.sha !== sha) {
  fail('the written block does not read back as the snapshot');
}
console.log(`wrote ${count} models`);
