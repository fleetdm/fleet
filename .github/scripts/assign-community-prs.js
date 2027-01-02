// Assigns each new community PR to the Engineering Manager (EM) of the product group that owns it.
//
// Runs from .github/workflows/assign-community-prs.yml on a schedule, always from main. It only reads
// PR metadata (author, body, file names) through the API. It never checks out or runs a PR's code.
//
// How a PR gets its group:
//   1. The `#g-*` label on the PR, or on an issue the PR links to with "Fixes #123", "Related issue: #123", etc.
//   2. Otherwise the changed file names, using .github/community-pr-routes.json.
//   3. Otherwise nothing. The PR stays unassigned and keeps showing in the Monday Slack post.
//
// The group's EM comes from the tables in handbook/company/product-groups.md.

const fs = require('fs');
const path = require('path');

const ROOT = path.join(__dirname, '..', '..');
const HANDBOOK = path.join(ROOT, 'handbook', 'company', 'product-groups.md');
const ROUTES = path.join(ROOT, '.github', 'community-pr-routes.json');

// Removes HTML comments. Like on GitHub, an unclosed comment hides the rest of the text.
function stripComments(markdown) {
  const [first, ...rest] = markdown.split('<!--');
  return first + rest.map((part) => part.split('-->').slice(1).join('-->')).join('');
}

// Returns { '#g-orchestration': 'sharon-fdm', ... }.
function parseManagers(markdown) {
  const managers = {};
  const text = stripComments(markdown);
  for (const section of text.split(/^### /m).slice(1)) {
    const em = section.match(/^\|\s*Engineering Manager\s*\|.*?\[@([A-Za-z0-9-]+)\]/m);
    const label = section.match(/for this product group is `(#g-[a-z0-9-]+)`/);
    if (label) {
      if (!em) {
        throw new Error(`No Engineering Manager found for ${label[1]} in product-groups.md`);
      }
      managers[label[1]] = em[1];
    }
  }
  if (Object.keys(managers).length === 0) {
    throw new Error('No product groups found in product-groups.md. Did its format change?');
  }
  return managers;
}

function loadRoutes(json, managers) {
  const { ignore, routes } = JSON.parse(json);
  for (const { group, assignee } of routes) {
    if (!assignee && !managers[group]) {
      throw new Error(`community-pr-routes.json uses ${group}, which has no section in product-groups.md`);
    }
  }
  return {
    ignore: ignore.map((pattern) => new RegExp(pattern, 'i')),
    routes: routes.map(({ group, assignee, pattern }) => ({
      owner: group || `@${assignee}`,
      assignee: assignee || managers[group],
      pattern: new RegExp(pattern, 'i'),
    })),
  };
}

// Issue numbers the PR says it closes or relates to, in the order they appear.
function linkedIssues(body) {
  const text = stripComments(body || '');
  const link =
    /\b(?:close[sd]?|fix(?:e[sd])?|resolve[sd]?|related issue)\b[\s:*]*(?:https:\/\/github\.com\/fleetdm\/fleet\/issues\/|fleetdm\/fleet#|#)(\d+)\b/gi;
  return [...new Set([...text.matchAll(link)].map((match) => Number(match[1])))];
}

function groupFromLabels(labels, managers) {
  return labels.find((label) => managers[label]);
}

function ownerFromFiles(files, { ignore, routes }) {
  const votes = new Map();
  for (const file of files) {
    if (ignore.some((pattern) => pattern.test(file))) {
      continue;
    }
    const match = routes.find(({ pattern }) => pattern.test(file));
    if (match) {
      const vote = votes.get(match.owner) || { owner: match.owner, assignee: match.assignee, files: 0 };
      vote.files++;
      votes.set(match.owner, vote);
    }
  }
  // Map keeps insertion order and sort is stable, so ties go to the owner that matched first.
  return [...votes.values()].sort((a, b) => b.files - a.files)[0];
}

// getIssueLabels(number) resolves to the labels of an issue. getFiles() resolves to the changed file names.
async function route({ labels, body }, { managers, rules, getIssueLabels, getFiles }) {
  let group = groupFromLabels(labels, managers);
  if (group) {
    return { owner: group, assignee: managers[group], reason: 'label on the PR' };
  }
  for (const number of linkedIssues(body).slice(0, 5)) {
    group = groupFromLabels(await getIssueLabels(number), managers);
    if (group) {
      return { owner: group, assignee: managers[group], reason: `label on #${number}` };
    }
  }
  const match = ownerFromFiles(await getFiles(), rules);
  return match ? { owner: match.owner, assignee: match.assignee, reason: 'changed files' } : null;
}

// `orgReader` is only used to list org members, since GITHUB_TOKEN can't see private ones.
async function run({ github, orgReader, core, dryRun }) {
  const repo = { owner: 'fleetdm', repo: 'fleet' };
  const managers = parseManagers(fs.readFileSync(HANDBOOK, 'utf8'));
  const rules = loadRoutes(fs.readFileSync(ROUTES, 'utf8'), managers);

  const members = new Set(
    (await orgReader.paginate(orgReader.rest.orgs.listMembers, { org: repo.owner, per_page: 100 })).map((m) => m.login)
  );
  // With the wrong token this list is only the few public members, and every Fleetie's PR would look like a community PR.
  if (members.size < 50) {
    throw new Error(`Only ${members.size} org members are visible. Check FLEET_GITHUB_TOKEN_MEMBERS_READ.`);
  }

  const open = await github.paginate(github.rest.pulls.list, { ...repo, state: 'open', per_page: 100 });
  const candidates = open.filter(
    (pr) =>
      !pr.draft &&
      pr.assignees.length === 0 &&
      pr.user &&
      pr.user.type !== 'Bot' &&
      !members.has(pr.user.login)
  );

  // Unmatched PRs stay unassigned, so they still show up first in the Monday Slack post (oncall-community-prs.yml).
  let failed = 0;
  for (const pr of candidates) {
    try {
      // If someone was assigned before and removed, a person made that call. Leave the PR alone.
      const events = await github.paginate(github.rest.issues.listEvents, {
        ...repo,
        issue_number: pr.number,
        per_page: 100,
      });
      if (events.some((event) => event.event === 'assigned')) {
        core.info(`#${pr.number}: skipped, it had an assignee before`);
        continue;
      }

      const result = await route(
        { labels: pr.labels.map((l) => l.name), body: pr.body },
        {
          managers,
          rules,
          getIssueLabels: async (number) => {
            try {
              const { data } = await github.rest.issues.get({ ...repo, issue_number: number });
              return data.labels.map((l) => (typeof l === 'string' ? l : l.name));
            } catch (err) {
              if (err.status === 404 || err.status === 410) {
                return [];
              }
              throw err;
            }
          },
          getFiles: async () =>
            (await github.paginate(github.rest.pulls.listFiles, { ...repo, pull_number: pr.number, per_page: 100 })).map(
              (f) => f.filename
            ),
        }
      );

      if (!result) {
        core.warning(`#${pr.number}: no product group matched`);
        continue;
      }
      core.info(`#${pr.number}: ${dryRun ? 'would assign' : 'assigning'} ${result.assignee} (${result.owner}, ${result.reason})`);
      if (!dryRun) {
        // Someone may have picked up the PR while this run was working through the list.
        const { data: current } = await github.rest.pulls.get({ ...repo, pull_number: pr.number });
        if (current.state !== 'open' || current.draft || current.assignees.length > 0) {
          core.info(`#${pr.number}: skipped, it changed during this run`);
          continue;
        }
        const { data } = await github.rest.issues.addAssignees({
          ...repo,
          issue_number: pr.number,
          assignees: [result.assignee],
        });
        // GitHub ignores people who can't be assigned instead of returning an error.
        if (!data.assignees.some((a) => a.login.toLowerCase() === result.assignee.toLowerCase())) {
          throw new Error(`GitHub did not assign ${result.assignee}. Do they still have write access?`);
        }
      }
    } catch (err) {
      failed++;
      core.error(`#${pr.number}: ${err.message}`);
    }
  }

  if (failed > 0) {
    core.setFailed(`${failed} PR(s) could not be processed`);
  }
}

module.exports = run;
Object.assign(module.exports, { parseManagers, loadRoutes, linkedIssues, ownerFromFiles, route });
