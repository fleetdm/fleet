# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## About Fleet

Fleet is an open-source platform for IT and security teams: device management (MDM), vulnerability reporting, osquery fleet management, and security monitoring. Go backend, React/TypeScript frontend, manages thousands of devices across macOS, Windows, Linux, iOS, iPadOS, Android, and ChromeOS.

## Architecture

### Backend request flow
HTTP request → `server/service/handler.go` routes → endpoint function (decode request) → service method (auth + business logic) → datastore method (SQL) → response struct

### Key layers
- **Types & interfaces**: `server/fleet/` — `Service` in `service.go`, `Datastore` in `datastore.go`
- **Service implementations**: `server/service/` — business logic, auth checks
- **Datastore (MySQL)**: `server/datastore/mysql/` — SQL queries, migrations
- **Enterprise features**: `ee/server/service/` — wraps core service with license checks
- **MDM**: `server/mdm/` — Apple, Microsoft, Android device management
- **Frontend**: `frontend/pages/` (routes), `frontend/components/` (reusable UI), `frontend/services/` (API client)
- **CLI tools**: `cmd/fleet/` (server), `cmd/fleetctl/` (management CLI), `orbit/` (agent)

### Enterprise vs core
- Core features: no special build tags, available in all deployments
- Enterprise features: in `ee/` directory, license checks at service layer
- Use `//go:build !premium` for core-only features when needed

## Terminology

The following terms were recently renamed. Use the new terms in conversation and new code, but don't rename existing variables or API parameters without guidance:
- **"Teams" → "Fleets"** — the concept of grouping hosts. Legacy code still uses `team_id`, `teams` table, etc.
- **"Queries" → "Reports"** — what was formerly a "query" in the product is now a "report." The word "query" now refers solely to a SQL query, which is one aspect of a report.

## Code comments

Keep comments concise and sparse — a diff should be mostly code, not comments. Comment to explain non-obvious "why" (constraints, gotchas, why the expected approach wasn't used), never to restate what the code obviously does, narrate the change, or cite the issue/PR that prompted it.

## Fleet-specific patterns

Go and API conventions (ctxerr error wrapping, error types, request/response structs, auth, slog, `new(expression)` pointers, endpoint registration) auto-load from `.claude/rules/` when you edit matching files — see `rules/fleet-go-backend.md`, `rules/fleet-api.md`, and `rules/fleet-database.md`. Reference example: `server/service/vulnerabilities.go`.

## Before writing a fix

- Identify WHERE in the request lifecycle the problem manifests (creation vs team-addition vs sync vs query). Fix it there, not at the reproduction step.
- Read the surrounding 100 lines. If similar checks exist nearby, follow their pattern exactly.
- If an endpoint has zero DB interaction, that's intentional. Adding DB calls needs justification.
- Cover ALL entry points for the same operation (single add, batch/GitOps, etc.).
- For declarative/batch endpoints, validate within the incoming payload, not against the DB.
- When checking for duplicates, exclude the current entity to avoid false conflicts on upserts.
- Run `go test ./server/service/` after adding new datastore interface methods — uninitialized mocks crash other tests.

## Opening a pull request

- The PR description MUST start from `.github/pull_request_template.md`. When creating a PR (e.g. `gh pr create`), use that file as the body and fill it in — do not open a PR with an empty or freeform description. A CI check (`check-pr-template`) fails PRs whose description is missing the template.
  - Exception: PRs that only change files under `handbook/` use the description format in the `handbook-pr` skill instead. The template is a code checklist, and `check-pr-template` doesn't run on handbook-only changes.
- Add a `## AI` section to the PR description, between the Testing and Frontend sections, containing an `**AI:** <tool> (<model ID>)` line with the tool you are running in and the exact model ID your environment reports (write `unknown` if it does not).

## Development commands

Check the `Makefile` for the full list of available targets. Key ones below.

### Building and running
```bash
make build          # Build fleet + fleetctl
make serve          # Start dev server (or: make up)
make generate-dev   # Webpack watch mode for frontend dev
make deps           # Install dependencies
```

### Testing
```bash
go test ./server/fleet/...                                          # Quick (no external deps)
MYSQL_TEST=1 go test ./server/datastore/mysql/...                   # MySQL integration
MYSQL_TEST=1 REDIS_TEST=1 go test ./server/service/...              # Service integration
MYSQL_TEST=1 go test -run TestFunctionName ./server/datastore/mysql/... # Specific test
yarn test                                                            # Frontend Jest tests
```

### Linting
```bash
make lint-go-incremental  # Go — ONLY changes since branching from main (use after editing)
make lint-go              # Go — full (use before committing)
make lint-js              # JS/TS linters
```

### Database
```bash
make migration name=CamelCaseName title="Sentence case title"   # Create new migration
make db-reset                       # Reset dev database
```

### CI test bundles
| Bundle | Packages | Env vars |
|--------|----------|----------|
| `fast` | No external deps | none |
| `mysql` | `server/datastore/mysql/...` | `MYSQL_TEST=1` |
| `service` | `server/service/` (unit) | `MYSQL_TEST=1 REDIS_TEST=1` |
| `integration-core` | `server/service/integration_*_test.go` | `MYSQL_TEST=1 REDIS_TEST=1` |
| `integration-enterprise` | `ee/server/service/integration_*_test.go` | `MYSQL_TEST=1 REDIS_TEST=1` |
| `integration-mdm` | MDM integration tests | `MYSQL_TEST=1 REDIS_TEST=1` |
| `fleetctl` | `cmd/fleetctl/...` | varies |
| `vuln` | `server/vulnerabilities/...` | varies |
| `main` | Everything else | varies |

## Skills and agents

Type `/` to see available skills. Key ones: `/test`, `/lint`, `/review-pr`, `/fix-ci`, `/spec-story`, `/new-endpoint`, `/new-migration`, `/bump-migration`, `/project`, `/fleet-gitops`, `/find-related-tests`.

Agents: **go-reviewer** (proactive after Go edits), **frontend-reviewer** (proactive after TS edits), **fleet-security-auditor** (on-demand for auth/MDM/security).

## Documentation

All Fleet documentation lives in this repo. Check these sources before searching the web:

- **`docs/`** — User-facing docs: feature guides, REST API reference, configuration, deployment, contributing
- **`handbook/`** — Internal procedures: engineering practices, company policies, product design
- **`articles/`** — Blog posts and tutorials

## Knowledge graph

A precomputed knowledge graph lives in `.okf/knowledge/`. **Check it before exploring the codebase** — it maps API endpoints to service code to documentation, saving you from grepping.

- **API endpoints:** Read `.okf/knowledge/api-endpoints/index.md` to find any REST API endpoint, its handler function, service file, and link to REST API docs. Example: look up `GET /api/v1/fleet/hosts/:id` → find `getHostEndpoint` in `server/service/hosts.go:848`.
- **Article/guide links:** Read `.okf/knowledge/article-links/index.md` to find which articles link to which docs and guides.
- **Code concepts:** `.okf/knowledge/server/service/*.go.md` files list every function, import, and symbol in that source file with line numbers — read these instead of scanning large `.go` files.
- **Search:** Run `okf search -q "<term>"` to find relevant concepts across the graph.

## Other references

- Linter config: `.golangci.yml`
- Activity types: `docs/API/global-audit-logs.md`
- Claude Code setup: `.claude/README.md`
