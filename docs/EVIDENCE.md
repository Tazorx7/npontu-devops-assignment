# Deployment Evidence

Recorded from the actual pipeline run and the running staging stack. Every block below is copied
output, not a template.

| Item | Value |
|---|---|
| Repository | `github.com/Tazorx7/npontu-devops-assignment` (public) |
| Commit deployed | `4677604cca967f27b8791e63a52fbaa70c85b240` (recorded run) |
| Workflow runs | `49237355285` (first green), `49237960445` (current, after action bumps) |
| Image tag | `ghcr.io/tazorx7/npontu-devops-assignment:sha-4677604cca967f27b8791e63a52fbaa70c85b240` |
| Image digest (as pulled) | `sha256:0ac884941557f777425c6ae6dc4fa81e5c60e1761fe68908eadb7cf18e90924f` |
| Staging host | the assignment workstation, podman 5.7.0 (rootless) + podman-compose |
| Image size | 13.9 MB |

## 1. Pipeline

Both jobs that run on push complete; deploy is skipped by design until a remote staging host is
attached (`vars.STAGING_ENABLED`), which mirrors the gating the assignment asks for.

```
✓ Test and static analysis
✓ Build and publish image
- Deploy to staging          (skipped: STAGING_ENABLED not set)
```

Published reference, from the pipeline log:

```
ghcr.io/tazorx7/npontu-devops-assignment:sha-4677604cca967f27b8791e63a52fbaa70c85b240
```

## 2. Staging deployment

The host pulls the published image anonymously (the GHCR package is public) and starts it with the
same compose file the remote path uses:

```
$ podman pull ghcr.io/tazorx7/npontu-devops-assignment:sha-4677604cca967f27b8791e63a52fbaa70c85b240
Writing manifest to image destination
5f50eeb134230ae176a3044a17c5ebad184415c26e10b6c5e4524dc0434b8579

$ ./deploy/deploy.sh --local
Deploying ghcr.io/tazorx7/npontu-devops-assignment:sha-4677604... locally on port 9000
podman-compose ... up -d
npontu-staging
Health response: {"status":"ok","version":"4677604cca967f27b8791e63a52fbaa70c85b240"}
Verified running version 4677604cca967f27b8791e63a52fbaa70c85b240
Deployment succeeded

$ podman compose -f deploy/docker-compose.yml ps
CONTAINER ID  IMAGE                                                STATUS                   PORTS                      NAMES
6dad2332ffdb  ghcr.io/tazorx7/npontu-devops-assignment:sha-467...  Up (healthy)             127.0.0.1:9000->9000/tcp    npontu-staging
```

The version line is the traceability check: the running process reports the commit SHA it was built
from, and `deploy.sh` fails the run if it does not match the triggering commit.

## 3. Runtime verification (post-deployment)

```
$ curl -s http://127.0.0.1:9000/
{"application":"npontu-devops-assignment","version":"4677604cca96...","environment":"staging","go_version":"go1.24.13","uptime_seconds":8.82}

$ curl -s http://127.0.0.1:9000/health
{"status":"ok","version":"4677604cca967f27b8791e63a52fbaa70c85b240"}

$ curl -s http://127.0.0.1:9000/readiness
{"status":"ready","version":"4677604cca967f27b8791e63a52fbaa70c85b240"}

$ podman exec npontu-staging id
uid=10001(app) gid=10001(app) groups=10001(app)

$ podman exec npontu-staging grep CapEff /proc/self/status
CapEff:	0000000000000000

$ podman exec npontu-staging touch /probe
touch: /probe: Read-only file system

$ podman inspect --format '{{.State.Health.Status}}' npontu-staging
healthy

$ podman inspect --format '{{.Config.User}}' npontu-staging
10001:10001
```

## 4. Security: before and after, same host

| Check | `security/Dockerfile.insecure` | Published image |
|---|---|---|
| `id` | `uid=0(root) gid=0(root) ...` | `uid=10001(app) gid=10001(app)` |
| `CapEff` | `00000000800405fb` (Docker default set) | `0000000000000000` |
| Write to `/app` | succeeds as root | `Permission denied` |
| Write to `/usr/local/bin` | succeeds as root | read-only filesystem |
| Package install | `apk-tools 2.14.4` present, writable | not present / not writable |

Full analysis: [security/SECURITY.md](../security/SECURITY.md).

## 5. Latest verified state (after dependency updates)

Dependabot bumps (`golang:1.25-alpine`, `alpine:3.25`) were merged through the same protected-branch
gate (PRs #6, #7, #9; evidence landing via #8), and the rebuilt image was redeployed and re-verified:

| Item | Value |
|---|---|
| Commit | `d98518608ec9e183e0a201ae40a708719795e8c9` |
| Base images | `golang:1.25-alpine` → `alpine:3.25` |
| Tag | `ghcr.io/tazorx7/npontu-devops-assignment:sha-d98518608ec9e183e0a201ae40a708719795e8c9` |
| Digest | `sha256:96fe67f2591b17523e528c408aa5cfbd5bdf1269c4a721b3ad732259339708fa` |
| Health | version match verified by `deploy.sh` |
| Identity | `uid=10001(app)`, `CapEff 0000000000000000`, `healthy` |

```
$ ./deploy/deploy.sh --local
Health response: {"status":"ok","version":"d98518608ec9e183e0a201ae40a708719795e8c9"}
Verified running version d98518608ec9e183e0a201ae40a708719795e8c9
Deployment succeeded

$ curl -s http://127.0.0.1:9000/
{"application":"npontu-devops-assignment","version":"d98518608ec9e183e0a201ae40a708719795e8c9","environment":"staging","go_version":"go1.25.14","uptime_seconds":0.18}

$ podman exec npontu-staging grep CapEff /proc/self/status
CapEff:	0000000000000000

$ podman inspect --format '{{.State.Health.Status}}' npontu-staging
healthy
```

## 6. Security scanning (klad)

[klad](https://github.com/Tazorx7/klad) (my own Rust auditor) scans the repo for Dockerfile
misconfigurations and leaked secrets. It is wired into the CI gate and fails the run on findings.

```
$ klad --ignore-file .kladignore -o table

[+] Success! No security findings detected.
```

The intentionally vulnerable demo is isolated by `.kladignore` (klad also reads it automatically).
Scanning the full repo with the ignore file bypassed still catches the flaw, which is the point of
the exercise:

```
$ klad --ignore-file /dev/null -o table

[!] Klad found 1 security finding(s):
+----------+---------+--------------------------------+------+-----------------------------------+-----------------------------------------------------+
| Severity | Rule ID | File                           | Line | Title                             | Remediation                                         |
+----------+---------+--------------------------------+------+-----------------------------------+-----------------------------------------------------+
| High     | DF-001  | ./security/Dockerfile.insecure | N/A  | Missing Non-Root User Instruction | Add a non-root user near the end of the Dockerfile. |
+----------+---------+--------------------------------+------+-----------------------------------+-----------------------------------------------------+
```

Two findings from the first scan were fixed rather than suppressed: DF-003 (`COPY . .` build
context) in the production Dockerfile, and the same pattern in the demo file. DF-001 in
`security/Dockerfile.insecure` is the intentional vulnerability and is the only ignored finding.

`klad` is installed in CI from a pinned commit and emits a SARIF artifact for each run.

## 7. Reproduce

```bash
git clone https://github.com/Tazorx7/npontu-devops-assignment
cd npontu-devops-assignment

# Local gates
gofmt -l . && go vet ./... && go test -race -count=1 ./...

# Staging: pull the published image for the current commit and deploy it
export IMAGE_REF="ghcr.io/tazorx7/npontu-devops-assignment:sha-$(git rev-parse HEAD)"
export EXPECTED_VERSION="$(git rev-parse HEAD)"
./deploy/deploy.sh --local
curl -s http://127.0.0.1:9000/health
podman exec npontu-staging id        # must be uid=10001
```
