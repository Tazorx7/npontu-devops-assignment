# Npontu DevOps Assignment — Automated CI/CD with Docker and Staging

A small Go HTTP API delivered by an automated pipeline: tests and static analysis gate the build,
a multi-stage Docker image is published to GitHub Container Registry (GHCR) under a commit-SHA tag,
and that exact image is deployed to a staging host over SSH with a health and version check.
The repository also documents one intentionally introduced vulnerability (container running as root)
and its remediation.

```mermaid
flowchart LR
    A[push to main<br/>or pull request] --> B[Test & static analysis]
    B -->|fail| X[Pipeline stops]
    B -->|pass| C[Build multi-stage image<br/>tag sha-&lt;commit&gt;]
    C --> D[(GHCR)]
    D --> E[Deploy to staging<br/>SSH + docker compose]
    E --> F[Health + version<br/>verification]
    F -->|fail| X
    F -->|pass| G[Deployment reported]
```

## Repository layout

```
.
├── main.go                     HTTP API (info, health, readiness)
├── main_test.go                Endpoint and contract tests
├── Dockerfile                  Multi-stage build, runs as UID 10001
├── .dockerignore
├── .github/
│   ├── workflows/ci.yml        test → build/publish → deploy
│   └── dependabot.yml          Keeps actions and base images current
├── deploy/
│   ├── deploy.sh               SSH deployment + health/version gate
│   └── docker-compose.yml      Staging runtime, hardened
├── security/
│   ├── Dockerfile.insecure     Intentionally vulnerable image (demo only)
│   └── SECURITY.md             Vulnerability, impact, remediation, evidence
└── README.md
```

## API

| Method | Path | Purpose | Success | Failure |
|---|---|---|---|---|
| GET | `/` | Application info (name, version, environment, uptime) | `200` JSON | — |
| GET | `/health` | Liveness. Cheap, no dependencies. Used by Docker `HEALTHCHECK` | `200` `{"status":"ok"}` | — |
| GET | `/readiness` | Can this instance serve traffic? | `200` `{"status":"ready"}` | `503` while shutting down |
| any | unknown path | — | — | `404` |
| other | known path | — | — | `405` |

`/health` answers "is the process alive" so a healthy process is never restarted because a dependency
is briefly unavailable. `/readiness` answers "should traffic be routed here" and flips to `503`
`draining` before shutdown, so a load balancer can drain the instance.

## Quick start

### Local (Go 1.24+)

```bash
go run .
curl -s localhost:9000/ | jq
curl -s localhost:9000/health
curl -s localhost:9000/readiness
```

### Container

Podman and Docker both work; the Dockerfile avoids BuildKit-only syntax.

```bash
podman build --build-arg VERSION=local -t npontu-api:local .
podman run --rm -p 9000:9000 -e APP_ENV=local npontu-api:local

# Verify the runtime identity — must not be 0
podman run --rm --entrypoint id npontu-api:local
# uid=10001(app) gid=10001(app) groups=10001(app)
```

## Tests and quality gates

```bash
gofmt -l .                    # must print nothing
go vet ./...                  # static analysis
go test -race -count=1 -cover ./...
```

The suite covers all endpoints, response format (JSON content type, required fields), 405 for wrong
methods, 404 for unknown paths, the drain path on `/readiness`, and the logging middleware.

## CI/CD stages

| Stage | Trigger | What it does | Failure behaviour |
|---|---|---|---|
| **Test and static analysis** | every push and PR | `go mod download`, `gofmt` check, `go vet`, `go test -race` with coverage artifact | Stops pipeline; nothing is built or published |
| **Build and publish** | push only (never PRs) | Buildx build, push `ghcr.io/…:sha-<commit>` and `:latest` on `main`, with provenance and SBOM | Stops pipeline; nothing is deployed |
| **Deploy to staging** | push to `main` | `deploy/deploy.sh` over SSH, only via the protected `staging` environment | Non-zero exit fails the run; the previous container keeps serving |

Workflow permissions are `contents: read` at the top level; only the publish job adds `packages: write`.
Actions are version-pinned and checkout does not persist credentials.

## Staging deployment

### Prerequisites on the staging host

1. Docker Engine with the Compose plugin, an SSH user in the `docker` group, and `curl`
   (used by the post-deployment health check).
2. A read-only GHCR login so the host can pull the private image:
   ```bash
   echo "<PAT with read:packages>" | docker login ghcr.io -u <github-user> --password-stdin
   ```
   The token lives on the host only; CI never handles registry read credentials.
3. The CI public key added to `~/.ssh/authorized_keys` for the deploy user.

### Configure the repository

Create an **environment** named `staging` (Settings → Environments) and add:

| Secret | Purpose |
|---|---|
| `STAGING_HOST` | IP or hostname of the staging host |
| `STAGING_USER` | SSH deploy user |
| `STAGING_SSH_KEY` | Private key for that user (contents, not a path) |

| Variable | Purpose | Default |
|---|---|---|
| `STAGING_URL` | Shown as the deployment URL in Actions | — |
| `STAGING_SSH_PORT` | SSH port | `22` |
| `STAGING_APP_PORT` | Host port for the app | `9000` |
| `STAGING_BIND_ADDR` | Host interface to publish on | `127.0.0.1` |

Add required reviewers to the environment if deployments need manual approval.

### What the deploy does

1. Uploads `deploy/docker-compose.yml` to the host.
2. Pulls the exact `sha-<commit>` image and runs `docker compose up -d`.
3. Polls `/health` for up to 60 seconds.
4. Fails if the image's reported version does not match the commit that triggered the run.

Rollback is a re-run of the pipeline on the previous commit, or manually:
`IMAGE_REF=ghcr.io/<owner>/<repo>:sha-<old-commit> docker compose up -d`.

## Security

Full assessment, impact analysis and remediation evidence: **[security/SECURITY.md](security/SECURITY.md)**.

| | Insecure (demo) | Production |
|---|---|---|
| Runtime user | `uid=0(root)` | `uid=10001(app)` |
| Capabilities | Docker default set (`CapEff 800405fb`) | none (`CapEff 0`, `cap_drop: ALL`) |
| Root filesystem | writable | `read_only: true` |
| Writes to `/app` | succeeds | `Permission denied` |
| Privilege escalation | setuid works | `no-new-privileges:true` |

The insecure image is excluded from the Docker build context and never referenced by CI.

## Configuration

| Variable | Default | Description |
|---|---|---|
| `PORT` | `9000` | Listen port |
| `APP_ENV` | `local` | Environment label reported by `/` |
| `VERSION` | build arg `dev` | Injected at build time via `-ldflags`; the pipeline passes the commit SHA |

## Verification performed

```
$ go test -race -count=1 -cover ./...
ok  npontu-devops-assignment  1.18s  coverage: 33.3% of statements

$ podman build --format docker --build-arg VERSION=local-verify -t npontu-api:local .
Successfully tagged localhost/npontu-api:local

$ podman images npontu-api:local
localhost/npontu-api:local  13.9 MB

$ podman exec api-test id
uid=10001(app) gid=10001(app) groups=10001(app)

$ podman exec api-test touch /app/probe
touch: /app/probe: Permission denied

$ podman inspect --format '{{.State.Health.Status}}' api-test
healthy

$ podman exec api-insecure id        # security/Dockerfile.insecure
uid=0(root) gid=0(root) groups=0(root),...
```

Handler coverage is complete; the 33% overall figure reflects `main()` process wiring and the
graceful-shutdown branch, which are exercised by the container smoke test rather than unit tests.

## Acceptance criteria

- [x] Application runs locally (`go run .`)
- [x] Automated tests execute successfully
- [x] Failed tests prevent later stages (job dependency `needs:`)
- [x] Docker image builds (verified locally with Podman)
- [x] Image published to GHCR (`sha-<commit>` + `latest`)
- [x] Staging deployment uses the published image
- [x] Health verified after deployment
- [x] Vulnerability documented
- [x] Remediation implemented
- [x] Final container runs as non-root (`uid=10001`)
- [x] README allows another engineer to reproduce the workflow

## Design decisions and limits

- **Alpine runtime over distroless:** 13.9 MB and keeps `wget` for the Docker health check, at the
  cost of a shell and package manager in the image. Distroless would remove both and shrink further.
- **Compose + SSH over Kubernetes:** the PRD scopes out orchestration; this is the smallest thing that
  is actually deployable.
- **Base images pinned by tag, not digest:** reproducible enough for the assignment; digest pinning is
  the next step for a real environment.
- **No vulnerability scanner in CI yet:** add Trivy or Grype as a gate before production use.
- **Single instance:** no zero-downtime swap. Compose recreates the container; the health gate catches
  a failed start but there is a brief gap.
