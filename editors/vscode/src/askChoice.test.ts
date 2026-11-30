import test from 'node:test';
import assert from 'node:assert/strict';
import { parseAskChoice } from './askChoice';

// The one-question subset: the shape the engine stores in `payload_json`.

const singleQuestion = {
  kind: 'user_interaction',
  questions: [
    {
      id: 'q1',
      prompt: 'Ship it?',
      options: [
        { id: 'yes', label: 'Yes' },
        { id: 'no', label: 'No' },
      ],
    },
  ],
};

test('a single question with two options parses', () => {
  assert.deepEqual(parseAskChoice(JSON.stringify(singleQuestion)), {
    questionId: 'q1',
    prompt: 'Ship it?',
    options: [
      { id: 'yes', label: 'Yes' },
      { id: 'no', label: 'No' },
    ],
  });
});

test('an already-parsed object and its JSON string are equivalent', () => {
  assert.deepEqual(parseAskChoice(singleQuestion), parseAskChoice(JSON.stringify(singleQuestion)));
});

test('two questions are not the in-place subset', () => {
  const two = {
    questions: [singleQuestion.questions[0], { ...singleQuestion.questions[0], id: 'q2' }],
  };
  assert.equal(parseAskChoice(two), null);
});

test('a question without a usable option is refused', () => {
  assert.equal(parseAskChoice({ questions: [{ id: 'q1', prompt: 'Ship it?', options: [] }] }), null);
  const malformed = {
    questions: [{ id: 'q1', prompt: 'Ship it?', options: [{ id: '', label: 'Yes' }, { label: 'No' }] }],
  };
  assert.equal(parseAskChoice(malformed), null);
});

test('allow_other (free text) is refused', () => {
  const other = {
    questions: [{ id: 'q1', prompt: 'Ship it?', allow_other: true, options: [{ id: 'yes', label: 'Yes' }] }],
  };
  assert.equal(parseAskChoice(other), null);
});

test('malformed input is refused, not thrown', () => {
  assert.equal(parseAskChoice('{not json'), null);
  assert.equal(parseAskChoice(''), null);
  assert.equal(parseAskChoice(null), null);
  assert.equal(parseAskChoice([]), null);
  assert.equal(parseAskChoice({}), null);
  assert.equal(parseAskChoice({ questions: 'nope' }), null);
  assert.equal(parseAskChoice({ questions: [{ prompt: 'no id', options: [{ id: 'a', label: 'A' }] }] }), null);
});
