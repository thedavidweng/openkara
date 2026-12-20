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
const mark = script('Mark the PR commit pending');
const publish = script('Publish the CLA result on the checked commit');
const phrase = 'I have read the CLA Document and I hereby sign the CLA';
const app = { id: 315546542, login: 'google-labs-stitch[bot]', type: 'Bot' };
const human = { id: 17, login: 'contributor', type: 'User' };
const repo = { id: 1180404522, full_name: 'thedavidweng/OpenKara' };
const head = 'a'.repeat(40);
const base = 'b'.repeat(40);
const changedHead = 'c'.repeat(40);
const branch = 'stitch/example';
const appCommit = { sha: head, author: app, committer: app, commit: { message: 'Example change' } };
const association = {
  number: 23, head: { sha: head, ref: branch, repo: { id: repo.id } },
  base: { ref: 'main', repo: { id: repo.id } },
};
const appRun = {
  event: 'pull_request', path: '.github/workflows/ci.yml', run_attempt: 1,
  actor: app, triggering_actor: app, head_sha: head, head_branch: branch,
  repository: repo, head_repository: repo, pull_requests: [association],
};

function fixture({
  opener = app, ref = branch, headRepo = repo, baseRef = 'main', commits = [appCommit],
  count = commits.length, getFailure = false, after = {}, commitFailure = false,
  eventName = 'pull_request_target', action = 'opened', sender = app, eventPR = association,
  historical = [], runFailure = false, comment, checkedPR = {},
} = {}) {
  const pr = {
    state: 'open', user: opener, commits: count, base: { repo, ref: baseRef, sha: base },
    head: { sha: head, repo: headRepo, ref }, ...checkedPR,
  };
  const context = {
    repo: { owner: 'thedavidweng', repo: 'openkara' }, issue: { number: 23 },
    serverUrl: 'https://github.com', runId: 31, eventName,
    payload: { action, sender, pull_request: eventPR, comment: { body: comment } },
  };
  const output = {};
  const statuses = [];
  const comments = [];
  const failures = [];
  const runLookups = [];
  let lookups = 0;
  let pages = 0;
  const currentPrompt = { id: 51, user: { id: 41898282 }, body: 'Contributor License bot' };
  const rest = {
    pulls: {
      get: async () => {
        if (getFailure) throw new Error('read unavailable');
        return { data: lookups++ === 0 ? pr : { ...pr, ...after } };
      },
      listCommits: 'listCommits',
    },
    actions: {
      listWorkflowRunsForRepo: async options => {
        runLookups.push(options);
        if (runFailure) throw new Error('runs unavailable');
        return { data: { workflow_runs: historical } };
      },
    },
    repos: { createCommitStatus: async record => statuses.push(record) },
    issues: {
      listComments: 'comments',
      updateComment: async record => comments.push(record),
    },
  };
  const github = {
    rest,
    paginate: async (method, options) => {
      assert.equal(options.per_page, 100);
      if (method === 'comments') return [currentPrompt];
      assert.equal(method, 'listCommits');
      pages++;
      if (commitFailure) throw new Error('commits unavailable');
      return commits;
    },
  };
  const core = {
    setOutput: (key, value) => { output[key] = value; },
    setFailed: message => failures.push(message),
  };
  return {
    output, statuses, comments, failures, runLookups, pages: () => pages,
    mark: () => mark(github, context, core, { env: {} }),
    publish: (env = {}) => publish(github, context, core, {
      env: {
        CHECKED_HEAD: head, PR_CHECK_RESULT: 'success', AGREEMENT_RESULT: 'success',
        CLA_DOCUMENT_URL: 'https://github.com/thedavidweng/openkara/blob/main/CLA.md',
        CLA_SIGN_PHRASE: phrase, STITCH_WAIVER: output['stitch-waiver'],
        STITCH_BASE: output['stitch-base'], STITCH_BRANCH: output['stitch-branch'], ...env,
      },
    }),
  };
}

test('trust boundary and existing signature action wiring', () => {
  const action = steps.get('Record and check signatures');
  assert.ok(action.includes("if: steps.pr.outputs.stitch-waiver != 'true'"));
  assert.match(action, /uses: contributor-license\/cla-action@2e483ec09841118c52af4716e8875eb9832d1dd2/);
  assert.match(action, /^          allowlist: thedavidweng,dependabot\[bot\],github-actions\[bot\],thedavidweng-release\[bot\]$/m);
  assert.ok(action.includes('custom-pr-sign-comment: ' + phrase));
  assert.ok(action.includes('CLA check runs again automatically after you comment.'));
  assert.ok(workflow.includes("if: always() && steps.pr.outputs.head != ''"));
  assert.doesNotMatch(workflow, /uses: actions\/checkout/);
});

for (const [label, params] of [
  ['App pull request', {}],
  ['App synchronize event', { action: 'synchronize' }],
  ['explicit recheck', { eventName: 'issue_comment', comment: 'recheck', sender: human, historical: [appRun] }],
]) {
  test(label + ' is approved only as an exception on the exact head', async () => {
    const f = fixture(params);
    await f.mark();
    assert.deepEqual(f.output, { head, 'stitch-base': base, 'stitch-branch': branch, 'stitch-waiver': 'true' });
    assert.equal(f.statuses[0].state, 'pending');
    assert.equal(f.pages(), 1);
    assert.deepEqual(f.runLookups, params.eventName === 'issue_comment'
      ? [{ owner: 'thedavidweng', repo: 'openkara', event: 'pull_request', branch, head_sha: head, per_page: 100 }]
      : []);
    await f.publish({ AGREEMENT_RESULT: 'skipped' });
    assert.deepEqual(f.statuses.map(({ sha, context, state }) => ({ sha, context, state })), [
      { sha: head, context: 'CLA', state: 'pending' }, { sha: head, context: 'CLA', state: 'success' },
    ]);
    assert.deepEqual(f.failures, []);
    assert.match(f.statuses[1].description, /no signature recorded/);
    assert.match(f.comments[0].body, /No signature was recorded/);
    assert.doesNotMatch(f.comments[0].body, /Signatures have been recorded/);
  });
}

for (const [label, params] of [
  ['another bot', { opener: { id: 21, login: 'another[bot]', type: 'Bot' } }],
  ['inconsistent App metadata', { opener: { ...app, id: 21 } }],
  ['different GitHub repo', { headRepo: { ...repo, id: 22 } }],
  ['different target branch', { baseRef: 'release' }],
  ['closed pull request', { checkedPR: { state: 'closed' } }],
  ['ordinary source branch', { ref: 'feature/a' }],
  ['explicit signature event', { eventName: 'issue_comment', comment: phrase }],
  ['unknown author metadata', { commits: [{ ...appCommit, author: null }] }],
  ['mixed committer metadata', { commits: [{ ...appCommit, committer: human }] }],
  ['human contributor trailer', { commits: [{ ...appCommit, commit: { message: 'Change\n\nCo-authored-by: Example <author@example.invalid>' } }] }],
  ['incomplete commits response', { count: 2 }],
  ['empty commits response', { commits: [] }],
  ['list head differs', { commits: [{ ...appCommit, sha: changedHead }] }],
  ['multi-commit app branch', { commits: [{ ...appCommit, sha: changedHead }, appCommit] }],
  ['non-app event without origin evidence', { sender: human }],
  ['App event for another head', { eventPR: { ...association, head: { ...association.head, sha: changedHead } } }],
  ['reopen without original evidence', { action: 'reopened' }],
  ['historical run without authentic trigger actor', { action: 'reopened', historical: [{ ...appRun, triggering_actor: human }] }],
  ['historical run is a rerun', { action: 'reopened', historical: [{ ...appRun, run_attempt: 2 }] }],
  ['historical run from another workflow', { action: 'reopened', historical: [{ ...appRun, path: '.github/workflows/other.yml' }] }],
  ['historical run lacks a PR binding', { action: 'reopened', historical: [{ ...appRun, pull_requests: [] }] }],
  ['historical run belongs to a different head', { action: 'reopened', historical: [{ ...appRun, head_sha: changedHead }] }],
]) {
  test(label + ' still uses the existing signature action', async () => {
    const f = fixture(params);
    await f.mark();
    assert.deepEqual(f.output, { head });
    await f.publish({ AGREEMENT_RESULT: 'failure' });
    assert.equal(f.statuses.at(-1).state, 'failure');
    assert.deepEqual(f.failures, []);
    assert.ok(f.comments[0].body.includes('```\n' + phrase + '\n```'));
  });
}

test('linked signed human follows normal success; unlinked human cannot pass', async () => {
  const f = fixture({ opener: human, commits: [{ ...appCommit, author: human }] });
  await f.mark();
  assert.deepEqual(f.output, { head });
  await f.publish();
  assert.equal(f.statuses.at(-1).state, 'success');
  assert.match(f.comments[0].body, /Signatures have been recorded/);
  const missing = fixture({ opener: human });
  await assert.rejects(missing.mark(), /linked commit author/);
  await missing.publish({ PR_CHECK_RESULT: 'failure', AGREEMENT_RESULT: 'skipped' });
  assert.equal(missing.statuses.at(-1).state, 'failure');
});

test('missing API data/errors cannot be approved', async () => {
  const missing = fixture({ getFailure: true });
  await assert.rejects(missing.mark(), /read unavailable/);
  assert.deepEqual(missing.statuses, []);
  const unavailable = fixture({ commitFailure: true });
  await assert.rejects(unavailable.mark(), /commits unavailable/);
  assert.deepEqual(unavailable.output, { head });
  await unavailable.publish({ PR_CHECK_RESULT: 'failure', AGREEMENT_RESULT: 'skipped' });
  assert.equal(unavailable.statuses.at(-1).state, 'failure');
  const missingOrigin = fixture({ action: 'reopened', runFailure: true });
  await assert.rejects(missingOrigin.mark(), /runs unavailable/);
  assert.deepEqual(missingOrigin.output, { head });
  await missingOrigin.publish({ PR_CHECK_RESULT: 'failure', AGREEMENT_RESULT: 'skipped' });
  assert.equal(missingOrigin.statuses.at(-1).state, 'failure');
  const wrongOutcome = fixture();
  await wrongOutcome.mark();
  await wrongOutcome.publish({ PR_CHECK_RESULT: 'failure', AGREEMENT_RESULT: 'skipped' });
  assert.equal(wrongOutcome.statuses.at(-1).state, 'failure');
  assert.equal(wrongOutcome.failures.length, 1);
});

test('stale head during qualification or result cannot be approved', async () => {
  const f = fixture({ after: { head: { sha: changedHead, repo, ref: branch } } });
  await assert.rejects(f.mark(), /head changed/);
  assert.deepEqual(f.output, { head });
  await f.publish({ PR_CHECK_RESULT: 'failure', AGREEMENT_RESULT: 'skipped' });
  assert.equal(f.statuses.at(-1).state, 'failure');
  const possibleWaiver = { STITCH_WAIVER: 'true', STITCH_BASE: base, STITCH_BRANCH: branch, AGREEMENT_RESULT: 'skipped' };
  for (const checkedPR of [
    { head: { sha: changedHead, repo, ref: branch } },
    { base: { repo, sha: changedHead, ref: 'main' } },
    { state: 'closed' },
  ]) {
    const stale = fixture({ checkedPR });
    await stale.publish(possibleWaiver);
    assert.equal(stale.statuses[0].state, 'failure');
    assert.equal(stale.statuses[0].sha, head);
    assert.equal(stale.failures.length, 1, 'native CLA Assistant must fail too');
  }
});
