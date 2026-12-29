# Upgrading

Upgrades migrate the database and there is no downgrade: the way back to an older
version is to restore a backup. OMC takes an encrypted backup automatically before it
applies a schema migration; [backup and restore runbook](../ops/sqlite-operations.md)
is the runbook for manual or scheduled backups and restores. Back up `.env` separately.


## From the console

When a newer release exists, **System Information** shows **Update now** beside Oh My
CPA or CLIProxyAPI across both container and native installations. You can also opt in
to scheduled automatic updates for OMC and CPA under **OMC Settings → Updates & auto-refresh**.

- **Container deployments (`oh-my-cpa-updater`)**: confirms and runs the sidecar to:
  1. pull the new image (for Oh My CPA this is the exact digest named by the release's
     Ed25519-signed manifest; for CLIProxyAPI it is the tag the container already uses);
  2. stop the running container and start a replacement with the same environment,
     volumes, ports, networks and Compose labels;
  3. wait for the replacement to report healthy, then remove the old container, or
     automatically restore the previous container if startup fails.
- **Native deployments (Windows, Linux, macOS, FreeBSD) & local `pnpm dev`**: upgrades
  Oh My CPA and a local native CLIProxyAPI directly in place — verifying OMC against the
  signed `release-manifest.json` and CPA against upstream `checksums.txt`, replacing only
  the executable while keeping `.env`, `data/`, and CPA configuration/auth files intact,
  restarting cleanly, and rolling back automatically on startup failure. When OMC runs on
  the host (including `pnpm dev`) and CLIProxyAPI runs as a local Docker container on the
  configured port, OMC automatically detects that container and updates it in place as well
  (while development and branch builds keep OMC self-updates disabled).
- **Hybrid or remote deployments** (Docker OMC + host/remote native CPA, native OMC +
  Docker CPA, or remote CPA on another host): run an updater on the CPA host and point
  OMC at it via `OMCPA_CPA_UPDATER_URL` and `OMCPA_CPA_UPDATER_TOKEN` (so
  `OMCPA_MASTER_KEY` never leaves the OMC host). Both commands bind `127.0.0.1:8090` by
  default; for cross-host access, forward it over an encrypted tunnel (SSH / WireGuard /
  Tailscale) or put it behind a TLS reverse proxy and bind an internal address. Never
  send updater bearer tokens over plaintext HTTP on an untrusted network:
  - Native CPA host: set `OMCPA_UPDATER_TOKEN` (or `OMCPA_MASTER_KEY`) and optionally
    `OMCPA_UPDATER_LISTEN_ADDR`, then run `oh-my-cpa updater serve --mode native`; set
    the same token in OMC's `OMCPA_CPA_UPDATER_TOKEN`.
  - Docker CPA host: run `docker run --rm --pull always -u 0 -v /var/run/docker.sock:/var/run/docker.sock wiziscool/oh-my-cpa:latest updater install --cpa-only`
    (pass `--publish <ip:port>` when binding beyond loopback and optional `--token <secret>`);
    copy the generated token printed by the installer into OMC's `OMCPA_CPA_UPDATER_TOKEN`.

Updating Oh My CPA disconnects the console for a few seconds and the page reloads on
the new version. Updating CLIProxyAPI restarts the gateway, which interrupts requests in
flight. Each update and its outcome are written to the audit log.

The action is not offered in these cases, and the page says which:

| Case | What to do |
| --- | --- |
| The image is pinned to a version tag or digest, for example `OMCPA_IMAGE=wiziscool/oh-my-cpa:vX.Y.Z` | Change the pin and redeploy. The console leaves a pinned image alone, because the next `docker compose up` would put the pinned version back over a database that has already been migrated |
| CPA runs outside this Docker host or on another machine without `OMCPA_CPA_UPDATER_URL` | Run `oh-my-cpa updater serve --mode native` (or `updater install --cpa-only`) on the CPA host and set `OMCPA_CPA_UPDATER_URL`, or update CPA where it runs |
| The build carries no release signing key, as a build from source does | Update by hand, below |
| The native executable directory is not writable or the supervising service has `Restart=no` | Grant write permission or delegate updates via `OMCPA_UPDATER_URL` / `OMCPA_UPDATER_RESTART_COMMAND` |


## By hand

In the directory that holds the Compose file:

```bash
docker compose pull oh-my-cpa oh-my-cpa-updater
docker compose up -d --no-deps oh-my-cpa oh-my-cpa-updater
```

Leave `oh-my-cpa-updater` out of both commands when the file does not declare it. When
running from a repository checkout instead of a standalone `compose.yml` directory, pass
`-f deploy/compose/compose.full.yml` or `-f deploy/compose/compose.omc.yml` for fresh
installs under `deploy/compose/`. For earlier checkouts that kept `deploy/.env` and
relative paths under `deploy/`, run from the repository root with
`--project-directory deploy -f <path>` so Compose preserves `deploy/.env`, the relative
bind paths, and the `deploy` project name and data volume.

This upgrades OMC and leaves CPA as it is. To move to a specific version, set
`OMCPA_IMAGE=wiziscool/oh-my-cpa:vX.Y.Z` in `.env` (or change the `image:` tag in a
custom Compose file). By default the database lives in the Docker volume
`<project>_oh-my-cpa-data` (`docker volume inspect` prints its host path), or in the host
directory configured by `OMCPA_DATA_PATH`. How releases are published is in
[Releasing](../dev/releasing.md).

## Enabling console updates on an existing deployment

A deployment whose Compose file has no `oh-my-cpa-updater` service gains one with a
single command on the Docker host. The Compose file is not edited:

```bash
docker run --rm --pull always -u 0 -v /var/run/docker.sock:/var/run/docker.sock wiziscool/oh-my-cpa:latest updater install
```

The command:

- finds the running Oh My CPA container, whichever Compose file started it. When more
  than one is running, add `--container <name>`; when CPA runs as a container the updater
  cannot identify, add `--cpa-container <name>`;
- creates a container named `oh-my-cpa-updater` from the same image, on a network of the
  same name, and attaches the console to that network. The console finds the updater by
  that name; no setting is added to either container, and CPA is not touched;
- replaces the console with the current release when it is older, with the rollback
  described above. A pinned console is left as it is.

`--pull always` fetches the current image: the host may hold an older
`wiziscool/oh-my-cpa:latest` that predates the updater. `-u 0` is needed because the
Docker socket belongs to root. Running the command again repairs or refreshes the
installation. `docker rm -f oh-my-cpa-updater` removes it, and the console then shows the
command again in place of the update action.

The updater container holds the Docker socket, which amounts to control of Docker on
that host. It runs with a read-only filesystem and no capabilities, publishes no port,
and accepts only two requests from the console: report status, and update Oh My CPA or
CLIProxyAPI. Meanwhile, `oh-my-cpa` itself never mounts the Docker socket and remains
non-root (`10001:10001`). `docs/operations.md` describes the security boundary.

A Compose file that later declares the `oh-my-cpa-updater` service itself conflicts with
the installed container's name: remove the standalone updater container first with
`docker rm -f oh-my-cpa-updater`.


## Compatibility for existing deployments

Normal upgrades (`Update now` in the console, or `docker compose pull && docker compose up -d`
using your existing `compose.yml` and `.env`) preserve your current data mount, running user,
ports, network and `OMCPA_BASE_PATH` without extra steps.

Only if you **replace your Compose file** with a newly downloaded `compose.full.yml` or
`compose.omc.yml`, check whether your earlier deployment relied on older defaults:

- **Earlier `deploy/compose.full.yml` or `deploy/compose.omc.yml` host bind mounts**:
  Older release Compose files kept under a `deploy/` subdirectory defaulted to
  `OMCPA_DATA_PATH=../oh-my-cpa-data` (and `../cpa/...` for CPA files), whereas the
  current Compose files default `OMCPA_DATA_PATH` to the `oh-my-cpa-data` named volume
  and CPA files to `./config.yaml`, `./auths`, `./logs` and `./plugins`. Before replacing
  an older `deploy/compose.*.yml` file, pin your existing host paths explicitly in
  `deploy/.env` so Compose does not switch to an empty volume:

  ```dotenv
  OMCPA_DATA_PATH=../oh-my-cpa-data
  # Full stack (deploy/compose.full.yml) only:
  CPA_CONFIG_PATH=../cpa/config.yaml
  CPA_AUTH_PATH=../cpa/auths
  CPA_LOG_PATH=../cpa/logs
  CPA_PLUGIN_PATH=../cpa/plugins
  ```

- **Earlier `/omc` sub-path deployments**:
  An existing container keeps its explicit `OMCPA_BASE_PATH` through the console updater
  and through `docker compose pull && docker compose up -d`. If an older custom Compose
  file omitted `OMCPA_BASE_PATH` while relying on `/omc`, set `OMCPA_BASE_PATH=/omc` in
  `.env` before upgrading if your reverse proxy still expects `/omc`.


Native executables upgrade by replacing the binary; see
[Upgrading a native install](native.md#upgrading-a-native-install).
