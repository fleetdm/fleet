---
name: seed-fma
description: Load a specific version of a Fleet-maintained app (FMA) into a fleet on a local dev server, or cache an app's two latest versions, by restarting the server pinned to an older commit of the FMA manifests and applying GitOps. Use when asked to "seed an FMA", get "version X of <app>" into a fleet, "cache the last two versions" of an app, or set up an older FMA version to test auto-update or GitOps version pinning.
allowed-tools: Bash, Read, Write, Edit, Grep, Glob
---

Seed this: $ARGUMENTS

A server started with `FLEET_DEV_MAINTAINED_APPS_BASE_URL` set to `https://raw.githubusercontent.com/fleetdm/fleet/<commit>/ee/maintained-apps/outputs` serves that commit's FMA manifests. GitOps then gets the version from that commit. `tools/software/fma-seeding/manifest_commits.txt` lists the commits that published each version.

## 1. Plan the passes

Regenerate the table if its `# to` header is older than `origin/main`:

```sh
head -2 tools/software/fma-seeding/manifest_commits.txt
go run ./tools/software/fma-seeding -to origin/main
```

Look up the newest commit for each app's two latest versions, with the installer URL from that commit's manifest. For one specific version, replace `awk '!seen[$4]++' | head -2` with `grep " $app 2026.6$" | head -1`.

```sh
for app in santa/darwin audacity/darwin; do
  grep " $app " tools/software/fma-seeding/manifest_commits.txt | awk '!seen[$4]++' | head -2 |
  while read commit date slug version; do
    url=$(curl -s "https://raw.githubusercontent.com/fleetdm/fleet/$commit/ee/maintained-apps/outputs/$slug.json" | jq -r --arg v "$version" '.versions[] | select(.version == $v) | "\(.installer_url) \(.sha256[0:10])"')
    echo "$commit $date $slug $version $url"
  done
done
```

```
920a3757f659da6bd6f433e5bf535d0621503889 2026-09-16 santa/darwin 2026.8 https://github.com/northpolesec/santa/releases/download/2026.8/santa-2026.8.dmg 229cbfca5a
5ad52ed2787bc73a8b5b59c1c103350c8f1a11c7 2026-08-31 santa/darwin 2026.7 https://github.com/northpolesec/santa/releases/download/2026.7/santa-2026.7.dmg 8504918fb6
f4360123b435a3bd6def99e708158984a9af1ec7 2026-09-30 audacity/darwin 4.0.1 https://github.com/audacity/audacity/releases/download/Audacity-4.0.1/audacity-macOS-4.0.1-arm64.dmg 278c8647b7
cf7447931e124ba1352bf9a4cb3483f95c3bd6bb 2026-09-08 audacity/darwin 4.0.0 https://github.com/audacity/audacity/releases/download/Audacity-4.0.0/audacity-macOS-4.0.0-arm64.dmg 266201f315
```

Tell the user before going on if a row has no URL, meaning no manifest at that commit. Also tell them if the URL has no version in it and the hash is `no_check` (for example `https://downloads.1password.com/mac/1Password.pkg`), because that download is today's build.

Each distinct commit is one pass, run oldest first so each app ends on its newest version. The plan above is four passes: 08-31, 09-08, 09-16, 09-30.

## 2. Find the server

Pick the fleetctl context, then look at the process on its port:

```sh
grep -nE '^  [A-Za-z0-9_-]+:$|address:' ~/.fleet/config
PID=$(lsof -nP -iTCP:8081 -sTCP:LISTEN -t)
ps -o command= -p $PID
lsof -a -p $PID -d cwd -Fn | sed -n 's/^n//p'
PARENT=$(ps -o ppid= -p $PID)
ps -o command= -p $PARENT
ps -o command= -p $(ps -o ppid= -p $PARENT)
```

The last four lines print the command, directory, parent and grandparent. Save the command and directory to restore at the end. Its env vars can't be read on macOS.

## 3. Preflight

From the server's directory:

- Use `./build/fleetctl`, since a `fleetctl` alias can be from another checkout. Run `make fleetctl` if it's missing. `--context` goes after the subcommand.
- Check the token with `./build/fleetctl api --context fleet2 me`. If you get an auth error, run `./build/fleetctl login --context fleet2 --email <email> --password <password>` and ask the user for the credentials.
- Check that `mysql.address`, `redis.address` and `s3.software_installers_endpoint_url` from the config are listening (defaults 3306, 6379, 9000). Without S3, GitOps fails after the download. Start a missing service with the running MySQL container's compose settings, so the ports match:

```sh
for port in 3406 6479 9100; do printf "$port "; lsof -nP -iTCP:$port -sTCP:LISTEN -t >/dev/null && echo up || echo down; done
C=$(docker ps --filter publish=3406 --format '{{.Names}}')
label() { docker inspect --format "{{index .Config.Labels \"com.docker.compose.project$1\"}}" $C; }
docker compose -p $(label) $(label .config_files | sed 's/^/-f /; s/,/ -f /g') --env-file $(label .environment_file) up -d s3
```

## 4. Check the cron window

While pinned, two crons read the pinned commit on their own:

- `maintained_apps_auto_update` makes the pinned manifest's version active for every FMA installer on every fleet, even if it's older. That downgrades the instance. It skips apps pinned to a literal `version`.
- `maintained_apps` rewrites the catalog from the pinned `apps.json`.

They run hourly from their last scheduled run. Restarts and `fleetctl trigger` don't change that. Minutes until the next run:

```sh
docker exec $C mysql -uroot -ptoor fleet -N -e "
SELECT name, TIMESTAMPDIFF(MINUTE, NOW(), MAX(created_at) + INTERVAL CEIL(TIMESTAMPDIFF(SECOND, MAX(created_at), NOW()) / 3600) HOUR)
FROM cron_stats WHERE stats_type = 'scheduled' AND name IN ('maintained_apps', 'maintained_apps_auto_update') GROUP BY name"
```

If that's shorter than all the passes, tell the user and start the first pass just after the next run. Restore before the run after it.

No rows means a fresh database. Both run about 30 seconds after the first start. That's safe, because there are no FMA installers to downgrade yet. GitOps rejects the slug until the catalog has filled, so wait for it or trigger `maintained_apps`.

## 5. Restart pinned, once per pass

The two env vars can't go in the `--config` YAML. The server ignores them without `--dev`, and FMAs need `--dev_license` or a license key.

Check these in order:

| Started by | Do |
|---|---|
| `fleet-hangar` parent | Ask the user to set both vars in Hangar's Server tab and restart there. Don't stop it, and don't edit its `settings.json`. |
| `make` grandparent | If `~/.fleet/last-serve-invocation` has `--dev --dev_license`, run `make serve` with both vars in front. Otherwise use the next row. |
| shell, has `--config` | Rerun the same command from the same directory with both vars. Add `--dev --dev_license` if missing. |
| shell, no `--config` | Its config is in env vars you can't read. Ask the user to restart it. |
| nothing listening | Ask the user how they run it. |

```sh
PORT=8081 SERVER_DIR=/Users/jonathan/repos/fleet-2 SERVE_ARGS='--dev --dev_license --config fleet-2-config.yaml'
COMMIT=5ad52ed2787bc73a8b5b59c1c103350c8f1a11c7
PIN=https://raw.githubusercontent.com/fleetdm/fleet/$COMMIT/ee/maintained-apps/outputs
kill $(lsof -nP -iTCP:$PORT -sTCP:LISTEN -t)
while lsof -nP -iTCP:$PORT -sTCP:LISTEN -t >/dev/null; do sleep 1; done
cd $SERVER_DIR
FLEET_DEV_MAINTAINED_APPS_BASE_URL=$PIN FLEET_DEV_MAINTAINED_APPS_FALLBACK_BASE_URL=$PIN ./build/fleet serve $SERVE_ARGS > /tmp/fleet-seed.log 2>&1 &
until lsof -nP -iTCP:$PORT -sTCP:LISTEN -t >/dev/null; do sleep 1; done
```

Set the fallback too, otherwise a missing manifest silently comes from `main`. If the log says migrations are missing, ask the user, because `prepare db` changes their database.

## 6. Apply each pass

Ask which fleet to use before the first pass. GitOps is declarative: for an existing fleet, add the apps to its existing YAML, because anything left out is removed. Each pass's file lists every app so far, at the last version applied. Earlier versions come from the cache, so the current commit doesn't need to publish them. Pass two of the plan:

```yaml
name: FMA-SEEDING
software:
  fleet_maintained_apps:
    - slug: santa/darwin
      version: "2026.7"
    - slug: audacity/darwin
      version: "4.0.0"
```

```sh
./build/fleetctl gitops --context fleet2 -f <file>
```

A new `version` for an app downloads it and keeps the previous one cached. If GitOps says the slug isn't supported, run `./build/fleetctl trigger --context fleet2 --name maintained_apps` and apply again.

After the last pass:

```sh
FLEET_ID=$(./build/fleetctl api --context fleet2 fleets | jq -r '(.fleets // .teams)[] | select(.name == "FMA-SEEDING") | .id')
./build/fleetctl api --context fleet2 -F fleet_id=$FLEET_ID -F available_for_install=true software/titles |
  jq -c '.software_titles[] | {name, active: .software_package.version, cached: (.software_package.fleet_maintained_versions | if . == null then null else map(.version) end)}'
```

```
{"name":"Audacity","active":"4.0.1","cached":["4.0.1","4.0.0"]}
{"name":"Santa","active":"2026.8","cached":["2026.8","2026.7"]}
```

`cached: null` means the title isn't an FMA, not that nothing was cached.

## 7. Restore

Restart the server with the command and directory from step 2, without the vars. If Hangar runs it, ask the user to remove the vars there. If it wasn't running before, leave it stopped.

## Testing the auto-update cron

Never trigger `maintained_apps_auto_update` while pinned. Seed as above, remove `version` from the YAML and apply, because a literal pin makes the cron skip the app. Then restore and run `./build/fleetctl trigger --context fleet2 --name maintained_apps_auto_update`.
