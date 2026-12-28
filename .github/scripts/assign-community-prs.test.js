'use strict';

const test = require('node:test');
const assert = require('node:assert');
const fs = require('fs');
const path = require('path');

const run = require('./assign-community-prs.js');
const { parseManagers, loadRoutes, linkedIssues, ownerFromFiles } = run;

const ROOT = path.join(__dirname, '..', '..');
const managers = parseManagers(fs.readFileSync(path.join(ROOT, 'handbook/company/product-groups.md'), 'utf8'));
const rules = loadRoutes(fs.readFileSync(path.join(ROOT, '.github/community-pr-routes.json'), 'utf8'), managers);

// Runs the script against a fake GitHub and returns the assignments it made.
async function runWith({ prs, issueLabels = {}, files = {}, events = {}, members, dryRun = false, ignoreAssign = false, changed = {} }) {
  const assigned = [];
  const failures = [];
  const all = prs.map((pr) => ({ state: 'open', draft: false, assignees: [], labels: [], body: '', user: { login: 'outsider', type: 'User' }, ...pr }));
  const api = {
    rest: {
      orgs: { listMembers: () => members || Array.from({ length: 80 }, (_, i) => ({ login: `fleetie${i}` })) },
      pulls: {
        list: () => all,
        get: async ({ pull_number: n }) => ({ data: { ...all.find((pr) => pr.number === n), ...changed[n] } }),
        listFiles: ({ pull_number: n }) => (files[n] || []).map((filename) => ({ filename })),
      },
      issues: {
        listEvents: ({ issue_number: n }) => events[n] || [],
        get: async ({ issue_number: n }) => {
          if (!issueLabels[n]) {
            throw Object.assign(new Error('Not Found'), { status: 404 });
          }
          return { data: { labels: issueLabels[n].map((name) => ({ name })) } };
        },
        addAssignees: async ({ issue_number: n, assignees }) => {
          assigned.push([n, ...assignees]);
          return { data: { assignees: ignoreAssign ? [] : assignees.map((login) => ({ login })) } };
        },
      },
    },
    paginate: async (method, params) => method(params),
  };
  const core = { info() {}, warning() {}, error() {}, setFailed: (message) => failures.push(message) };
  await run({ github: api, orgReader: api, core, dryRun });
  return { assigned, failures };
}

test('every product group in the handbook has an Engineering Manager', () => {
  assert.ok(Object.keys(managers).length >= 7);
  for (const manager of Object.values(managers)) {
    assert.match(manager, /^[A-Za-z0-9-]+$/);
  }
});

test('parseManagers fails when a group has no Engineering Manager', () => {
  const markdown = '### New group\n\n| Tech Lead | x |\n\n> The label for this product group is `#g-new`.\n';
  assert.throws(() => parseManagers(markdown), /No Engineering Manager/);
});

test('loadRoutes fails on a group that is not in the handbook', () => {
  assert.throws(() => loadRoutes('{"ignore":[],"routes":[{"group":"#g-gone","pattern":"x"}]}', managers), /#g-gone/);
});

test('linkedIssues reads closing keywords and related issues, and skips template comments', () => {
  const body = '<!-- Resolves #123 -->\n**Related issue:** Resolves #10\nFixes https://github.com/fleetdm/fleet/issues/11, see #12';
  assert.deepEqual(linkedIssues(body), [10, 11]);
  assert.deepEqual(linkedIssues(null), []);
  assert.deepEqual(linkedIssues('Fixes #1 <!-- a <!-- Fixes #2 --> Fixes #3 <!-- Fixes #4'), [1, 3]);
});

test('ownerFromFiles uses the most common owner and ignores tests and changes files', () => {
  const files = ['changes/1-android', 'server/mdm/android/a_test.go', 'server/vulnerabilities/nvd/a.go', 'server/vulnerabilities/nvd/b.go', 'orbit/a.go'];
  assert.equal(ownerFromFiles(files, rules).owner, '#g-supply-chain');
  assert.equal(ownerFromFiles(['handbook/people/README.md'], rules), undefined);
});

test('the label on the linked issue wins over the changed files', async () => {
  const { assigned } = await runWith({
    prs: [{ number: 1, body: 'Resolves #10' }],
    issueLabels: { 10: ['bug', '#g-byod'] },
    files: { 1: ['server/vulnerabilities/nvd/a.go'] },
  });
  assert.deepEqual(assigned, [[1, managers['#g-byod']]]);
});

test('a missing linked issue falls back to the changed files', async () => {
  const { assigned } = await runWith({ prs: [{ number: 1, body: 'Resolves #10' }], files: { 1: ['server/vulnerabilities/nvd/a.go'] } });
  assert.deepEqual(assigned, [[1, managers['#g-supply-chain']]]);
});

test('skips drafts, Fleeties, bots, assigned PRs, and PRs that had an assignee before', async () => {
  const { assigned, failures } = await runWith({
    prs: [
      { number: 1, draft: true },
      { number: 2, user: { login: 'fleetie1' } },
      { number: 3, user: { login: 'renovate[bot]', type: 'Bot' } },
      { number: 4, assignees: [{ login: 'x' }] },
      { number: 5 },
    ],
    events: { 5: [{ event: 'assigned' }, { event: 'unassigned' }] },
    files: Object.fromEntries([1, 2, 3, 4, 5].map((n) => [n, ['orbit/a.go']])),
  });
  assert.deepEqual(assigned, []);
  assert.deepEqual(failures, []);
});

test('skips a PR that someone picks up, closes, or drafts during the run', async () => {
  const { assigned, failures } = await runWith({
    prs: [{ number: 1 }, { number: 2 }, { number: 3 }, { number: 4 }],
    files: Object.fromEntries([1, 2, 3, 4].map((n) => [n, ['orbit/a.go']])),
    changed: { 1: { assignees: [{ login: 'x' }] }, 2: { state: 'closed' }, 3: { draft: true } },
  });
  assert.deepEqual(assigned, [[4, managers['#g-orchestration']]]);
  assert.deepEqual(failures, []);
});

test('leaves a PR unassigned when nothing matches', async () => {
  const { assigned, failures } = await runWith({ prs: [{ number: 1 }], files: { 1: ['articles/a.md'] } });
  assert.deepEqual(assigned, []);
  assert.deepEqual(failures, []);
});

test('a dry run assigns nobody', async () => {
  const { assigned } = await runWith({ prs: [{ number: 1 }], files: { 1: ['orbit/a.go'] }, dryRun: true });
  assert.deepEqual(assigned, []);
});

test('stops when the token can only see public members', async () => {
  await assert.rejects(runWith({ prs: [{ number: 1 }], members: [{ login: 'fleetie1' }] }), /org members are visible/);
});

test('fails when GitHub ignores the assignee', async () => {
  const { failures } = await runWith({ prs: [{ number: 1 }], files: { 1: ['orbit/a.go'] }, ignoreAssign: true });
  assert.equal(failures.length, 1);
});
