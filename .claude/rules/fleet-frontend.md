---
paths:
  - "frontend/**/*.ts"
  - "frontend/**/*.tsx"
---

# Fleet Frontend Conventions

## Component Structure
Every component should have this 4-file structure:
- `ComponentName.tsx` — Main component
- `_styles.scss` — Component-specific SCSS styles
- `ComponentName.tests.tsx` — Tests
- `index.ts` — Named export

Use the component generator for new components:
```
./frontend/components/generate -n PascalCaseName -p optional/path/to/parent
```

## React Query
- Prefer `useQuery` over manual `useState`/`useEffect` for API data
- Use `useMutation` for write operations — invalidate related queries on success
- Use the `enabled` option to defer a query until its dependencies are ready

### Query keys

The `queryKey` must list every parameter that the `queryFn` passes to the API. The `QueryClient` is a singleton shared across the app, so any parameter missing from the key causes cross-entity cache bleed (for example, data fetched for team A being served to team B).

Rules:
- Always use an array, even when there are no parameters — `useQuery(["me"], ...)`, not `useQuery("me", ...)`.
- Every argument the `queryFn` forwards to the API must also appear in the key.

Example:

```ts
useQuery(
  ["aggregateProfileStatuses", teamId], // teamId is in the key...
  () => mdmAPI.getProfilesStatusSummary(teamId) // ...because the API call receives it
);
```

## API Services
- API clients live in `frontend/services/entities/`
- Use `sendRequest(method, path, body?, queryParams?)` from `frontend/services/`
- Endpoint constants in `frontend/utilities/endpoints.ts`
- Build query strings with `buildQueryStringFromParams()` from `frontend/utilities/url/`
- Build full paths with `getPathWithQueryParams(path, params)` — auto-filters undefined/null values

## Read after write
Never follow a write with a `GET` to learn what the write did. The `GET` can be answered by a read replica, or by another server instance's cache (app config is cached per instance for 1 second), and return the state from before the write: a success toast over a page that hasn't changed.

- Update state from the write's response: `setConfig(await configAPI.update(changes))`, or `queryClient.setQueryData(key, response)` in a mutation's `onSuccess`.
- When the result is known without a response (a delete, a toggle), set it locally.
- If the endpoint doesn't return the state the UI needs, change the endpoint to return it, read on the primary (`ctxdb.RequirePrimary(ctx, true)`), instead of adding a follow-up `GET`.
- Invalidating queries after a mutation (see React Query) is for data the response doesn't describe, like a paginated list the new row belongs to. It is not a way to read back what was just written.
- Exception: after a failed write that may have partly applied, a reload is fine as a best effort. The error carries no state, and a stale answer only leaves the page as it was.

Anti-pattern:
```ts
await teamsAPI.update(changes, teamId);
const { team } = await teamsAPI.load(teamId); // may predate the write
```

## Permission Checking
Use helpers from `frontend/utilities/permissions/permissions.ts`:
- Global roles: `permissions.isGlobalAdmin(user)`, `isGlobalMaintainer(user)`, `isOnGlobalTeam(user)`
- Team roles: `permissions.isTeamAdmin(user, teamId)`, `isTeamMaintainer(user, teamId)`, `isTeamObserver(user, teamId)`
- Multi-team: `permissions.isAnyTeamAdmin(user)`, `isOnlyObserver(user)`
- License: `permissions.isPremiumTier(config)`, `isFreeTier(config)`
- MDM: `permissions.isMacMdmEnabledAndConfigured(config)`, `isWindowsMdmEnabledAndConfigured(config)`

## Team Context
Use the `useTeamIdParam` hook for team-scoped pages:
- `currentTeamId`: -1 (All teams), 0 (No team), or positive team ID
- `teamIdForApi`: undefined (All teams), 0 (No team), or positive ID — **always use this for API calls**
- `handleTeamChange(newTeamId)` to switch teams
- `isTeamAdmin`, `isTeamMaintainer`, `isObserverPlus` for role checks

## Routing & URL state
Use react-router, not `window.location` / `window.history`. Direct window mutation desyncs react-router's location state.
- Read query params from `location.query`, not `URLSearchParams(window.location.search)`.
- Mutate the URL with `router.replace`/`router.push` or `browserHistory.replace`/`.push`, not `window.history.replaceState`.
- Auto-correcting a missing/invalid query param inside a `useEffect` MUST use `router.replace`, not `router.push`, so browser Back isn't trapped.
- Internal `<CustomLink>` (and any `router.push` / `<Link>`) to a fleet-scoped route MUST preserve the current fleet via `getPathWithQueryParams(PATHS.X, { fleet_id: teamId })`. Linking to the bare path drops fleet context and lands the user on the wrong fleet. Applies to any path that reads `fleet_id` from the query string (most `/software`, `/hosts`, `/policies`, `/queries`, `/controls` routes). `getPathWithQueryParams` filters undefined/null, so pass `teamId` directly — `fleet_id=0` (No team) is a valid, intentional value and must be preserved.

## Notifications
- Use `notify.success(msg)` / `notify.error(msg, { response })` / `notify.batch([...])` from `components/ToastNotification`.
- **When showing a success toast and navigating, call `notify.success` before `router.push` / `router.replace`** — the reverse order can break auto-dismiss on the destination page.
- Success toasts auto-dismiss after 5s by default; error toasts are sticky by default.

## XSS Prevention
- ALWAYS sanitize user-generated HTML before `dangerouslySetInnerHTML`. Approved helpers:
  - `DOMPurify.sanitize(html, options)` — arbitrary HTML. Configure allowed tags/attributes explicitly: `{ ADD_ATTR: ["target"] }`
  - `syntaxHighlight(value)` from `frontend/utilities/helpers.tsx` — JSON/code previews. Input must be a value to JSON-serialize (object/array/primitive), not a pre-built string of user content
  - `ClickableUrls` from `frontend/components/ClickableUrls/` — plain text that may contain URLs, rendered as clickable links
- See `frontend/docs/patterns.md#security-considerations` for full guidance, including frontend pitfalls common in AI-assisted code

## String Utilities
Use helpers from `frontend/utilities/strings/stringUtils.ts`:
- `capitalize(str)`, `capitalizeRole(role)` — handle special casing (Observer+)
- `pluralize(count, singular, pluralSuffix, singularSuffix)` — "1 host" vs "2 hosts"
- `stripQuotes(str)`, `strToBool(str)` — input parsing
- `enforceFleetSentenceCasing(str)` — respects Fleet stylization rules

## Buttons
Always use `<Button icon="name">` — the `<Button><Icon /></Button>` child pattern is not allowed; icon-only buttons must set `ariaLabel`.

## Software titles

### Display name
Render software title names via `getDisplayedSoftwareName(name, display_name, bundle_identifier?)` from `pages/SoftwarePage/helpers.tsx` — never raw `t.name` or open-coded `display_name || name`. See `frontend/docs/patterns.md`.

### Icons
`<SoftwareIcon name={...}>` uses `name` for fallback icon matching when `icon_url` is null (Fleet-maintained apps depend entirely on this). Pass the **raw** `name`, never `getDisplayedSoftwareName(...)` or `display_name`, or admin renames will break the icon match. When a flattened row carries only one name field, add a sibling `iconName` (raw) field and feed THAT to `<SoftwareIcon>`. See `frontend/docs/patterns.md` and #47123.

## Styling (SCSS + BEM)
- Define `const baseClass = "component-name"` at the top of the component
- Elements: `` className={`${baseClass}__element-name`} ``
- Modifiers: `` className={`${baseClass}--modifier`} ``
- Use `classnames()` for conditional classes
- Style files use underscore prefix: `_styles.scss`
- Prefer `gap` over `margin` for spacing between sibling elements when the parent is `display: flex`/`grid`. Use the layout mixins from `frontend/styles/var/mixins.scss`: `vertical-card-layout`, `vertical-form-layout`, `vertical-modal-layout`, `vertical-page-layout`, `vertical-page-tab-panel-layout`, `vertical-data-set-layout`
- **Row hover-reveal actions** (a button/dropdown that only appears when the containing row is hovered): add `className="row-hover-button"` to the element. The fade + `:focus-visible` reveal is defined for `tr` in `frontend/components/TableContainer/_styles.scss` and for `.paginated-list__row` in `frontend/components/PaginatedList/_styles.scss` — don't hand-roll a local `opacity: 0` / `:hover { opacity: 1 }` per-consumer. Never fade only `.children-wrapper` — bordered/filled `Button` variants (e.g. `secondary`) leave an empty button frame behind.

## Forms
Cap free-text inputs' `maxLength` to the backend column length (check `server/datastore/mysql/schema.sql`, don't guess) via `inputOptions={{ maxLength: NAME_MAX_LENGTH }}` on `InputField`, using a local constant.

## Validation

**Read [frontend/docs/patterns.md#data-validation](../../frontend/docs/patterns.md#data-validation) before adding or editing form validation — that doc is authoritative.** Use the `useFormValidation` hook (`frontend/hooks/useFormValidation.ts`) rather than re-implementing the behavior; it encodes all of the rules below. Reference migrations: `UserForm`, `ApiUserForm`. Fleet diverges from what mainstream React libraries (Formik, react-hook-form, MUI, Ant Design) do by default on submit-button behavior, error timing, error position, and copy tone. Pattern-matching from another React app will land you in these specific mistakes:
- No visible required-field indicator (no `*`, no `(required)` suffix). Users discover requirements via post-interaction errors.
- Submit button stays enabled with invalid fields. Only disable during in-flight submission, or when the form is disabled by GitOps mode. On click, the handler runs client-side validation first — if invalid, it surfaces errors inline and returns without calling the API.
- Field errors clear on **focus**, not on typing.
- Re-validate on blur of a dirty field, never on keystroke.
- Error text renders in the field's label slot via `FormField` (replaces the label). No separate error line below the input.
- Field-specific server errors: render inline AND fire a toast (long forms may scroll the field off-screen).
- Copy: verb + object + constraint. `Enter your email`, not `Email is required`. No terminal periods on field errors (toasts for system/transport errors are the carve-out).

## GitOps mode gating

Gating components disable their editors when BOTH `gitopsCompatible` AND `gitOpsModeEnabled` are `true`. Defaults vary per component (some default `gitopsCompatible` to `true`, others to `false`), check the signature, don't assume. Some components read `gitOpsModeEnabled` internally via `useGitOpsMode(...)` and don't accept it as a prop; passing it is a TS error. When wiring a GitOps-backed form, set `gitopsCompatible` explicitly and only pass `gitOpsModeEnabled` if the component's prop type takes it.

## Lists & rows
User-typed free-text fields (`name`, `title`, `label`, `description`) inside an `UploadList` `ListItemComponent`, a `__row` flex container with sibling actions/badges, or a `TableContainer` open-text cell — wrap the value in `<TooltipTruncatedText value={...} />` and give the immediate parent `flex: 1; min-width: 0`.

Anti-pattern:
```tsx
<span className={`${baseClass}__row-name`}>{item.name}</span>
```

## Tooltips
Arrowless `TooltipWrapper` is `bottom-start` with left-aligned bubble text. Only override `position` or `text-align` when the anchor uses `showArrow` (pointed callout).

## UI copy punctuation
Full sentences end in a period, in any surface. Exception: external-link ending (icon acts as the period). Fragments: period them on descriptive surfaces (tooltips, helpText, toast body), not on terse labels (buttons, column headers, placeholders, modal titles). Field errors: see Validation.

## Interfaces & Types
- Interface files live in `frontend/interfaces/` with `I` prefix: `IHost`, `IUser`, `ILabel`
- Legacy pattern: some files export both PropTypes (default export) and TypeScript interfaces (named export)
- New code should use TypeScript interfaces only
- API interface naming: use `*FormData` for form-driven request bodies, `*ApiParams`/`*QueryParams` for request params, `*Response` for API responses, `*QueryKey` when typing a React Query key. Avoid `*Body`, `*PostBody`, `*Payload`, `*Request` for API request bodies. `*PreviewPayload` is fine for outgoing webhook shapes (matches the "Preview payload" UI terminology).

## Hooks & Context
- Custom hooks in `frontend/hooks/` — e.g., `useTeamIdParam`, `useCheckboxListStateManagement`
- Context providers in `frontend/context/` — `AppContext` for global state, `NotificationContext` for flash messages

## Tier modes (Fleet Free + Primo mode)
Load the `tier-modes` skill when:
- **Adding a new top-level page, feature page, or significant UI surface** (modal, side panel, dashboard, settings section, new tab) — for the end-of-task gap check on whether Free / Primo behavior was decided.
- **Introducing NEW tier gating to code that doesn't have it yet** — to follow the established gating patterns.

Editing inside already-gated code (adding a field to a premium-only form, fixing a bug in a paywalled flow) doesn't need this — the tier decision is already made there.

## Terminology
- "Teams" are now called "fleets" in the product. Code still uses `team_id`, `useTeamIdParam`, `permissions.isTeamAdmin`, etc. — don't rename existing APIs, but use "fleet" in new user-facing strings and comments.
- "Queries" are now called "reports." The word "query" now refers solely to a SQL query. Code still uses `useQuery`, `queryKey`, etc. for React Query — that's unrelated to the product terminology change.
- "Self-service" (adjective, modifies a noun) takes a hyphen; "self service" (noun) doesn't. Product-wide decision.
  - Adjective: "self-service categories", "self-service software", "Self-service tab"
  - Noun: "install from self service", "Fleet Desktop > Self service", "(self service)", standalone labels like Chip/Tab/Toggle text

## Command palette
If you edit `frontend/router/paths.ts` or `frontend/router/index.tsx`, add a new MDM connector / singleton config, add a new global create / automation / settings action, or add a new picker action, load the `command-palette` skill before finishing — these changes almost always need a matching entry under `frontend/components/CommandPalette/groups/`. The palette is for navigation and global actions — not per-entity (row-level) operations, bulk-select actions, or per-view UI toggles.

## Page titles
A new route needs a `frontend/router/page_titles.ts` entry (specific subpaths before their parent; lookup is first prefix match), or must set `document.title` itself if dynamic. Unmatched routes keep the previous page's tab title.

## Test coverage

Ship tests with new reusable components/hooks/utilities (co-located `*.tests.tsx`), bug fixes (one `it("...")` named for the regression, fails without the fix), and new user-visible logic in a widget or page (submit, validation, filter/sort, empty/loading/error, tier/permission). Skip copy-only, styling-only, and presentational refactors.

New reusable code shouldn't lower the frontend function-coverage delta on the PR (Codecov `frontend` flag, informational — see `codecov.yml`). Legacy files without tests are grandfathered; don't retrofit unless you're already touching them.

**Do not:**
- Snapshot-test as a substitute for behavior assertions.
- Assert on class names, internal state, or private handlers.
- Delete a failing test to unblock CI — update the assertion if behavior changed; otherwise the test just caught a regression.

Mechanics (`renderWithSetup` vs `createCustomRenderer`, MSW handlers, entity mocks, semantic queries, `userEvent`, React Query assertion style) live in [frontend/docs/patterns.md#testing](../../frontend/docs/patterns.md#testing).

## Linting & Formatting
- ESLint: extends airbnb + typescript-eslint + prettier
- Prettier: default config (`.prettierrc.json`)
- `console.log` is allowed (`no-console` is off) — useful for debugging, but clean up before merging
- `react-hooks/exhaustive-deps` is enforced as a warning — include all dependencies in hook dependency arrays
- Run `make lint-js` or `yarn lint` and `npx prettier --check frontend/` before submitting

## Readability
- **Never nest ternaries.** Use flat `{cond && (...)}` blocks, or extract a helper function that returns early (`const content = getContent();`). Applies to JSX and plain TS.
- **Prefer `const` + extracted helpers over `let` + reassignment.** When you have conditional branches that each set the same variable, pull them into a small `getFoo()` function that returns early.
