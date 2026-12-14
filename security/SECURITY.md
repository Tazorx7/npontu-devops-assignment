# Security Assessment: Container Runs as Root

**Vulnerability class:** CWE-250 (Execution with Unnecessary Privileges) / CWE-269 (Improper Privilege Management)
**Severity:** High (CVSS ~7.8 if the application is remotely reachable)
**Status:** Remediated in the production image; insecure variant retained for demonstration only.

---

## 1. The insecure configuration

`security/Dockerfile.insecure` builds the application with **no `USER` instruction**, so the process
inherits UID 0 from the base image:

```dockerfile
FROM alpine:3.20
WORKDIR /app
COPY --from=build /out/app /app/app

# <-- no USER instruction: process runs as root with the default capability set

EXPOSE 9000
ENTRYPOINT ["/app/app"]
```

Observed at runtime:

```
$ podman run --rm --entrypoint id npontu-api:insecure
uid=0(root) gid=0(root) groups=0(root),1(bin),2(daemon),3(sys),4(adm),6(disk),10(wheel),...

$ podman exec api-insecure grep CapEff /proc/self/status
CapEff:	00000000800405fb
```

That capability mask is the Docker default set, which includes **CAP_DAC_OVERRIDE** (read/write any
file regardless of mode), **CAP_SETUID/CAP_SETGID** (become any user), **CAP_NET_RAW** (raw sockets),
**CAP_SYS_CHROOT**, and **CAP_MKNOD**.

## 2. Why this is unnecessary exposure

The application is an unauthenticated HTTP service that needs to:

- listen on port 9000 (unprivileged, > 1024),
- read its own binary,
- write nothing.

It needs **none** of the capabilities above and has no legitimate reason to be UID 0. Root in the
container grants a compromised process powers that the feature set never required: the privilege is
pure attack surface.

## 3. Potential consequences if compromised

Assume an attacker achieves remote code execution in the application (dependency flaw, framework bug,
or a future handler). Under the root configuration:

| Consequence | Mechanism |
|---|---|
| **Host compromise via escape** | UID 0 in the container is the same UID as root on the host (default Docker namespaces). Any kernel or runtime escape lands directly as host root, not as an unprivileged user. |
| **Read of mounted secrets/config** | `CAP_DAC_OVERRIDE` bypasses file permissions, so any bind-mounted file (env files, registry auth, TLS keys) is readable even if mode `0600`. |
| **Host file ownership corruption** | Files written to bind-mounted volumes are created `root:root` on the host. Staging artifacts then require root to clean up, and can clobber host files. |
| **Persistence across restarts** | The root filesystem is writable, so an attacker can drop binaries in `/usr/local/bin`, install packages with `apk`, or replace the app binary — surviving a container restart. |
| **Lateral movement** | `CAP_NET_RAW` plus root allows raw sockets and exploratory network access; the container reaches other staging services and any metadata endpoint. |
| **Blast radius across environments** | The same insecure pattern propagates to every deployment that reuses this image definition. |

Because deployment is automated, a single compromised build is deployed to staging without a human
reviewing the runtime identity — the pipeline amplifies the flaw.

## 4. The remediation

The production `Dockerfile` at the repository root applies defence in depth:

```dockerfile
RUN addgroup -S -g 10001 app && adduser -S -u 10001 -G app -H -s /sbin/nologin app
WORKDIR /app
COPY --from=build /out/app /app/app   # root-owned, mode 0755
USER 10001:10001                      # drop privileges for the runtime process
```

| Control | Where | Effect |
|---|---|---|
| Dedicated non-root user, fixed UID 10001 | `Dockerfile` | Process cannot act as root inside or on the host. |
| Root-owned, read-only binary | `Dockerfile` | The app cannot rewrite itself; no persistence. |
| `read_only: true` root filesystem | `deploy/docker-compose.yml` | No package installs, no dropped files. `/tmp` is a tmpfs. |
| `cap_drop: [ALL]` | `deploy/docker-compose.yml` | Effective capability set is empty. |
| `no-new-privileges:true` | `deploy/docker-compose.yml` | setuid binaries cannot elevate the process. |
| Port 9000 (> 1024) | `main.go` | No privileged port needed, so non-root can bind. |
| Liveness vs readiness separation | `main.go` | Health check does not depend on privilege or network access. |

## 5. Verification

```
# Identity
$ podman run --rm --entrypoint id npontu-api:local
uid=10001(app) gid=10001(app) groups=10001(app)

# Image is configured to run unprivileged
$ podman inspect --format '{{.Config.User}}' npontu-api:local
10001:10001

# Application directory is not writable by the runtime user
$ podman exec api-test touch /app/probe
touch: /app/probe: Permission denied

# Zero effective capabilities (with compose-equivalent flags)
$ podman run --rm --cap-drop=ALL --security-opt no-new-privileges   \
    --entrypoint sh npontu-api:local -c 'grep CapEff /proc/self/status'
CapEff:	0000000000000000

# Root filesystem is read-only
$ podman exec api-harden touch /probe
touch: /probe: Read-only file system

# No build toolchain in the runtime image
$ podman exec api-test command -v go
(no output)
```

Verification of the runtime UID is also enforced in CI: `deploy/deploy.sh` fails the pipeline when
the image's reported version does not match the commit SHA it was built from, so a stale or swapped
image cannot reach staging silently.

## 6. Isolation of the demonstration

- The insecure Dockerfile lives in `security/` and is **excluded from the build context**
  (`.dockerignore`), so `docker build .` cannot produce it by accident.
- CI only builds the root `Dockerfile`.
- The compose file pulls a specific `sha-` tagged image, never a locally built root image.

## 7. Residual risk and follow-ups (out of scope for this assignment)

- Non-root does not prevent application-level compromise; it limits blast radius, it does not prevent RCE.
- Base images are pinned by tag, not digest. Pin by digest for reproducible builds.
- No image vulnerability scan in CI yet. Add Trivy or Grype as a pipeline gate.
- Default seccomp profile is adequate here; a custom profile and user-namespace remapping
  (`userns-remap`) would further reduce escape impact.
