import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';

const workflow = readFileSync(new URL('../.github/workflows/cla.yml', import.meta.url), 'utf8');
const steps = new Map(workflow.split(/^      - name: /m).slice(1).map(step => {
  const end = step.indexOf('\n');
  return [step.slice(0, end), step.slice(end + 1)];
}));
const script = name => {
  const step = steps.get(name);
  assert.ok(step, name);
  const lines = step.split('\n');
  const start = lines.indexOf('          script: |');
  assert.notEqual(start, -1, name);
  const body = lines.slice(start + 1);
  while (body.at(-1) === '') body.pop();
  assert.ok(body.length && body.every(line => line === '' || line.startsWith('            ')), name);
  const AsyncFunction = Object.getPrototypeOf(async () => {}).constructor;
  return new AsyncFunction('github', 'context', 'core', 'process', body.map(line => line.slice(12)).join('\n'));
};
const mark = script('Mark the CLA pending');
const publish = script('Publish the CLA result on the checked commit');
const phrase = 'I have read the CLA Document and I hereby sign the CLA';
const bot = { id: 315546542, login: 'google-labs-stitch[bot]', type: 'Bot' };
const human = { id: 17, login: 'contributor', type: 'User' };
const head = 'a'.repeat(40);
const changedHead = 'c'.repeat(40);

function fixture({ opener = human, authors = [opener], count = authors.length, getFailure = false, movedHead = head } = {}) {
  const context = {
    repo: { owner: 'thedavidweng', repo: 'openkara' }, issue: { number: 23 },
    serverUrl: 'https://github.com', runId: 31,
  };
  const output = {};
  const statuses = [];
  const comments = [];
  let lookups = 0;
  const github = {
    rest: {
      pulls: {
        get: async () => {
          if (getFailure) throw new Error('read unavailable');
          return { data: { user: opener, commits: count, head: { sha: lookups++ === 0 ? head : movedHead } } };
        },
        listCommits: 'listCommits',
      },
      repos: { createCommitStatus: async record => statuses.push(record) },
      issues: { listComments: 'comments', updateComment: async record => comments.push(record) },
    },
    paginate: async (method, options) => {
      assert.equal(options.per_page, 100);
      if (method === 'comments') return [{ id: 51, user: { id: 41898282 }, body: 'Contributor License bot' }];
      assert.equal(method, 'listCommits');
      return authors.map(author => ({ author }));
    },
  };
  const core = { setOutput: (key, value) => { output[key] = value; } };
  return {
    output, statuses, comments,
    mark: () => mark(github, context, core, { env: {} }),
    publish: agreement => publish(github, context, core, {
      env: {
        CHECKED_HEAD: output.head, AGREEMENT_RESULT: agreement,
        CLA_DOCUMENT_URL: 'https://github.com/thedavidweng/openkara/blob/main/CLA.md',
        CLA_SIGN_PHRASE: phrase,
      },
    }),
  };
}

test('trust boundary and signature action wiring', () => {
  const action = steps.get('Record and check signatures');
  assert.doesNotMatch(action, /^        if:/m);
  assert.match(action, /uses: contributor-license\/cla-action@2e483ec09841118c52af4716e8875eb9832d1dd2/);
  assert.match(action, /^          allowlist: thedavidweng,dependabot\[bot\],github-actions\[bot\],thedavidweng-release\[bot\],google-labs-stitch\[bot\]$/m);
  assert.ok(action.includes('custom-pr-sign-comment: ' + phrase));
  assert.ok(action.includes('CLA check runs again automatically after you comment.'));
  assert.ok(steps.get('Publish the CLA result on the checked commit').includes("if: always() && steps.pr.outputs.head != ''"));
  assert.doesNotMatch(workflow, /uses: actions\/checkout/);
  assert.match(workflow, /^concurrency:\n  group: cla-signatures\n  queue: max/m);
});

for (const [label, params] of [
  ['signed human', {}],
  ['multi-commit bot PR', { opener: bot, authors: [bot, bot] }],
]) {
  test(label + ' goes from pending to success', async () => {
    const f = fixture(params);
    await f.mark();
    assert.deepEqual(f.output, { head });
    assert.equal(f.statuses[0].state, 'pending');
    await f.publish('success');
    assert.equal(f.statuses.at(-1).state, 'success');
    assert.match(f.comments[0].body, /Signatures have been recorded/);
  });
}

test('missing signature fails and keeps the signing instructions', async () => {
  const f = fixture();
  await f.mark();
  await f.publish('failure');
  assert.equal(f.statuses.at(-1).state, 'failure');
  assert.ok(f.comments[0].body.includes('```\n' + phrase + '\n```'));
});

for (const [label, params, error] of [
  ['human PR with only bot commits', { authors: [bot] }, /linked commit author/],
  ['PR with more than 100 commits', { count: 101 }, /at most 100 commits/],
]) {
  test(label + ' cannot pass', async () => {
    const f = fixture(params);
    await assert.rejects(f.mark(), error);
    await f.publish('skipped');
    assert.equal(f.statuses.at(-1).state, 'failure');
  });
}

test('a failed PR read writes nothing', async () => {
  const f = fixture({ getFailure: true });
  await assert.rejects(f.mark(), /read unavailable/);
  assert.deepEqual(f.output, {});
  assert.deepEqual(f.statuses, []);
});

test('the checked commit fails when the PR head moves', async () => {
  const f = fixture({ movedHead: changedHead });
  await f.mark();
  await f.publish('success');
  assert.equal(f.statuses.at(-1).state, 'failure');
  assert.equal(f.statuses.at(-1).sha, head);
});
