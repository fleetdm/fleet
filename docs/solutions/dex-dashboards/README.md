# DEX dashboards

Scripts that build nine dashboards from the Fleet API for macOS, Windows, and Linux: Hardware lifecycle, Software usage, Patch velocity, AI governance, Connectivity, Analytics, Sustainability, Experience score, and Policies. An overview page sums up all nine and links to each one. A daily Claude Code routine runs them and publishes all ten pages as one private claude.ai Artifact: the overview is its main page, and each dashboard is a page in its own folder. To set them up, follow the guide: [Build DEX dashboards with Fleet and Claude](https://fleetdm.com/guides/build-dex-dashboards-with-fleet-and-claude).

| File | What it does |
|:--|:--|
| `collect.py` | Reads hosts, software, and the DEX reports from the Fleet API, several requests at a time. It only sends `GET` requests, and keeps only the software rows a page reads. Leaves out devices assigned to Fleet in Apple Business that haven't enrolled yet. Also reads your organization's light and dark logos for the page header from Fleet's logo endpoint, which needs no token. A logo set by URL instead is read from the config when the API user may read it and its host can be reached; otherwise the pages show Fleet's mark. |
| `vendor.py` | Reads the latest releases from outside Fleet: macOS from SOFA (`sofafeed.macadmins.io`), Windows builds from Microsoft's Security Update Guide (`api.msrc.microsoft.com`), and fleetd, osquery, and Fleet Desktop from Fleet's update server (`updates.fleetdm.com`). It only sends `GET` requests. When a source can't be reached, the pages that use it fall back to the newest version the fleet runs and say so. |
| `build.py` | Builds each dashboard page and updates its history, or builds the overview from the dashboards' histories. Writes each page's data and history as compressed files, split into parts when they're too big for one artifact file. |
| `run.py` | Collects, reads the latest releases, then builds all nine pages and the overview in one process, and prints the publish calls for the artifact: one call, or several of up to 60 MB each on a large fleet. The routine calls this. |
| `bundle.py` | Packages the code above into one file for the routine and prints its sha256. Also writes the artifact's first page, and with `--artifact`, a page for each old artifact of a setup from before the pages were combined. |
| `templates/` | Page templates. |
| `dex-reports.yml` | The 18 DEX reports the dashboards read: six for Macs, three for Windows security, two for AI governance on every platform (AI tools and agent usage), four for Sustainability (two for Macs, one each for Windows and Linux), and three that list each computer's apps on large fleets (one per platform). |
| `routine-prompt.md` | The routine's prompt, with placeholders the setup fills in. |
| `github-workflow.yml` | A GitHub Actions workflow that runs the scripts on a schedule, keeps the histories on a branch, and publishes the pages to GitHub Pages. To set it up, follow [Build DEX dashboards with GitHub Actions](https://fleetdm.com/guides/build-dex-dashboards-with-github-actions). |
| `github-update-workflow.yml` | An optional GitHub Actions workflow that opens a pull request in your repository when Fleet's copy of these scripts changes. It never runs the scripts. |

The scripts need Python 3.9 or later and no third-party packages. To try them locally, set `FLEET_URL` and `FLEET_API_TOKEN`, then run:

```sh
python3 run.py --work ./work --first-run --site ./site
```

That writes the artifact's files under `work/out`: `index.html` is the overview, and each dashboard is `<page>/index.html` with its `data/` folder (its data files and `history.gz.txt`, and more parts on a large fleet). `--site` also writes a copy for your own web server, the same tree without histories. Pages link to each other by relative path. A click swaps the content under the top nav without reloading the page, and `#<tab name>` on the overview's address (for example `#patching`) opens that dashboard. Serve the folder over HTTP, because pages fetch their data files. On later runs, copy `work/out` somewhere else, for example to `last`, and pass it with `--in last` so each page picks up its history.

## Large fleets

The scripts are tested with simulated fleets of up to 100,000 computers. Three things keep a large fleet within what Fleet and an artifact can handle:

- **Compressed data files.** Each page's data and history are JSON compressed with gzip, then base64-encoded so the artifact serves them as text (`.gz.txt`): about a fifth of the size. A file whose JSON is bigger than about 40 MB is split into parts, so no file passes the artifact's 16 MB limit. The page fetches and decompresses its files before it draws. A history from before compression (`history.json`) still loads; the next run checks that the compressed copy reads back the same, then replaces it. One publish carries at most 64 MB, so run.py splits the publish into batches. A page's history can go in an earlier batch than the page, but a page always goes with its data parts and `data/history-page.txt`, a list of the page's files and sizes that the next run reads back with the histories, and a history goes with its own parts. Pages that shrink publish first. run.py stops with a FATAL error if all the files together, or the artifact after any batch, pass 240 MB, under the 256 MB one artifact version holds. To stay inside these limits, Patching times updates from the last 90 days up to about 44,000 computers and fewer above that: 40 days at 100,000 (`DEX_PATCH_HOST_DAYS`, 4,000,000 computer-days, never less than 30 days).
- **Software from reports.** On a fleet of more than 5,000 computers (at the last run) with the three `DEX - Software - Tracked apps` reports set up, each computer's apps come from those reports, one small row per computer, instead of its whole software inventory, which is the biggest load the scripts put on Fleet. Each report must run on every computer of its platform, globally or in each computer's fleet; otherwise the run stops and names the report and fleet. A computer the reports have no row for yet is left out of the software counts, and Patch velocity keeps its last app versions. `DEX_SOFTWARE` picks a source either way.
- **Fewer Get host calls.** List hosts returns each computer's policy results and end user (from Fleet 4.93.0; before that, Get host supplies the end user's department and email domain, kept with the other details). Get host is only needed for battery health, custom host vitals, GeoIP country, and the marketing model name, which change slowly: on a fleet of more than 2,000 computers, each computer's are fetched every 7 days, at most 10,000 a run, and reused in between from Hardware lifecycle's history. A fleet moving to this fetches them over its first few runs; until then, computers not yet fetched have no battery, warranty, or country.

A run that needs more than about 9 minutes saves what it collected under `--work`, including each report it finished reading, prints a line starting with `CONTINUE`, and exits with code 3. Run the same command again to pick up where it stopped. `DEX_WORKERS` sets how many requests go to Fleet at once (default 8). Lower it if your Fleet server is busy during runs.

## Environment variables

- `DEX_WARRANTY_VITAL`: the custom host vital that holds warranty end dates as `YYYY-MM-DD`. The default is `AppleCare warranty expiration`.
- `DEX_GRID_INTENSITY`: grams of CO2 per kWh for computers with no GeoIP country. Without it, Sustainability uses the figure for the fleet's most common country.
- `DEX_WORKERS`: requests to Fleet at once (default 8).
- `DEX_TITLE`: the artifact's name, shown as the overview's title. The default is `DEX dashboards`.
- `DEX_SOFTWARE`: where each computer's apps come from: `report` (the tracked apps reports), `fleet` (each computer's software inventory from List hosts), or `auto` (the default: the reports on fleets of more than 5,000 computers that have them set up).
- `DEX_DETAIL_DAYS`, `DEX_DETAIL_MAX`: on fleets of more than 2,000 computers, how many days to reuse each computer's Get host fields (default 7) and how many computers to fetch them for in one run (default 10,000), longest-waiting first. Above `DEX_DETAIL_DAYS` × `DEX_DETAIL_MAX` computers (70,000), each computer waits about computers ÷ `DEX_DETAIL_MAX` runs instead.
- `DEX_COMPANY_DOMAINS`: comma-separated email domains that count as company sign-ins for coding agents. Without it, AI governance uses the domains of end users from the identity provider, leaving out personal email providers such as gmail.com.
- `DEX_SCORING_FILE`: a JSON file of experience score settings, in the shape **Download settings** saves on the Experience score page. Settings saved on the Claude artifact win over it. `run.py --scoring FILE` wins over both, for one run.

## Experience score

Experience score is built last, from the other pages' data. Its history keeps each computer's signals, one character per signal per day, not its score, so the page scores every day with the current settings and a settings change applies to the past too. On Claude, settings saved on the page live in the artifact's database, and the routine copies them into the `--in` folder as `experience/scoring.json` before it builds. `build.py` keeps the same scoring in Python for the overview's Experience score card, so the card matches the page once a run picks up the latest settings. The history keeps a year of days up to about 13,000 computers, and never less than 35 days: about 50 days at 100,000 computers.
