# Kurix architecture

This document describes how the Phase 1 code is organised and the decisions that later phases build on.

## One engine, two interfaces

The CLI and the web UI share the same engine (`internal/inspect`). The CLI calls it in-process; the UI calls it through the HTTP API (`internal/api`). This keeps behaviour identical across interfaces: a pod the CLI reports as `Critical` is `Critical` in the UI too.

`kurix serve` embeds the compiled UI (`web/dist`) into the binary with `go:embed`, so a release is a single file with no runtime dependencies.

## Engine (`internal/inspect`)

The `Inspector` wraps a `kubernetes.Interface`. Each view method (`Nodes`, `Pods`, `Deployments`, `Events`) lists resources and converts them to small, UI-friendly structs. `Health` composes those views into a cluster summary with per-namespace roll-ups and a list of `Finding`s sorted by severity.

### Health classification

Every resource gets a `Status`: `Healthy`, `Warning`, `Critical` or `Unknown`.

| Resource | Critical | Warning |
|---|---|---|
| Node | `Ready` is not `True` | Memory/Disk/PID pressure, network unavailable, or cordoned |
| Pod | `Failed`; container reason in CrashLoopBackOff, ImagePullBackOff, ErrImagePull, CreateContainerConfigError, OOMKilled, etc.; Pending and Unschedulable | Pending (other); running but not all containers ready; 5 or more restarts |
| Deployment | 0 available replicas (desired > 0) | Fewer available than desired |

A namespace takes the worst status of its pods and deployments; the cluster takes the worst of all findings.

`Finding` is intentionally the seed of the Phase 2 diagnostics model: Phase 2 rules will emit findings with evidence (events, log excerpts, spec fields) attached, and Phase 3 will correlate them into an RCA report.

## API (`internal/api`)

- Go 1.22+ `net/http` routing with method patterns (`GET /api/v1/...`).
- A `readOnly` middleware rejects every non-GET/HEAD request with `405`, except `POST` to the local setup API when it is mounted (it writes Kurix's own files, never a cluster). Write endpoints in later phases will be added behind an approval workflow, not by relaxing this guard.
- Each request gets a 30-second timeout; engine errors map to `502`, timeouts to `504`.
- Unknown `/api/*` paths return JSON `404`; other paths fall back to the SPA's `index.html`.

## Live updates (`internal/live`)

`kurix serve` starts shared informers for nodes, pods, deployments and events. Their handlers record which kinds changed; a 500 ms debounce turns bursts (such as a rollout) into one notification. `GET /api/v1/watch` streams these as Server-Sent Events (`event: change`, `data: {"kinds":["pods"]}`) with a heartbeat every 20 s. The stream carries no cluster data: views re-fetch through the normal read endpoints, so there is one code path for what the UI shows. The UI subscribes once (`web/src/lib/live.tsx`), re-fetches views whose kinds changed, highlights rows whose status signature changed, and falls back to polling when the stream is down.

## Cluster access (`internal/kube`)

Standard kubeconfig loading rules (`--kubeconfig`, `$KUBECONFIG`, `~/.kube/config`) with an optional `--context`, falling back to the in-cluster service account. Client-side rate limits (20 QPS, burst 40) keep Kurix from adding load to a cluster that may already be struggling.

## AWS onboarding (`internal/onboard`, `internal/connect`, `internal/setupapi`)

Kurix can build cluster access from an AWS SSO sign-in, following Wayfinder's approach (isolated AWS config, `aws eks get-token` in the kubeconfig, SSM port forwarding through a bastion, no keys):

- **Sign-in** uses the IAM Identity Center device authorization flow (`ssooidc` RegisterClient, StartDeviceAuthorization, CreateToken). The token is cached in the AWS CLI's format and place (`~/.aws/sso/cache/<sha1("kurix")>.json`), so `aws eks get-token` and `aws ssm start-session` reuse the same sign-in, and it is refreshed with its refresh token.
- **Accounts and roles** come from `sso:ListAccounts` and `sso:ListAccountRoles`. Role credentials (`sso:GetRoleCredentials`) are held in memory only. AWS clients are built by hand, never from `~/.aws` or environment credentials.
- **Discovery** runs a bounded worker pool (6 accounts x 6 regions): `ec2:DescribeRegions` for the enabled regions, `eks:ListClusters` and `DescribeCluster`, `eks:ListAccessEntries` to check the SSO role is mapped, and for private endpoints `ec2:DescribeInstances` and `ssm:DescribeInstanceInformation` to rank bastion hosts. Errors in one account or region are reported, not fatal.
- **Configure** writes `~/.kurix/aws/config` (sso-session plus one profile per account and role) and `~/.kurix/kubeconfig` (exec plugin `aws eks get-token` with `AWS_CONFIG_FILE`/`AWS_PROFILE`; SSM clusters point at `127.0.0.1:<port>` with `tls-server-name`).
- **`connect.Manager`** implements the API's `Inspector` by delegating to the current cluster. `Use(context)` opens the SSM tunnel when the context needs one, probes the API server, and only then swaps, so a failed switch keeps the working connection. A dropped tunnel is reopened on the next request.
- **`setupapi`** exposes this to the UI under `/api/v1/setup/`, mounted only on loopback listeners, with Host, header and Origin checks. Long steps (sign-in approval, discovery) run in the background and the UI polls their status.

All of these are interfaces over the AWS SDK, so the tests run against fakes; nothing in CI talks to AWS.

## Demo mode (`internal/demo`)

`--demo` swaps the real clientset for client-go's fake clientset seeded with a synthetic cluster that exhibits common failures (CrashLoopBackOff, OOMKilled, ImagePullBackOff, Unschedulable, node pressure, NotReady node). It supports offline demos, UI development and smoke tests. All demo data is labelled as synthetic.

## Web UI (`web/`)

React 19 + TypeScript built with Vite. No component library: a small set of components (`Page`, `StatusBadge`, filters) and one stylesheet keep the bundle small and easy to restyle. Views auto-refresh every 30 seconds. The namespace filter lives in the URL (`?ns=`) so views are linkable.

## Extending to later phases

| Phase | Where it plugs in |
|---|---|
| 2 – Diagnostics | New `internal/diagnose` package: rules that take inspector output plus extra reads (pod logs, ReplicaSets, probes) and emit evidence-backed findings. |
| 3 – RCA | `internal/rca`: correlates findings, events, rollout history and logs into a report per workload. |
| 4 – Advanced | Additional rule sets (networking, security, configuration) on the same rule interface. |
| 5 – AI | A provider interface for LLMs that receives only collected evidence and returns an explanation with citations to that evidence. |
| 6 – Remediation | `internal/remediate` with a separate opt-in RBAC role, an approval queue, dry-run previews and an audit log. |
