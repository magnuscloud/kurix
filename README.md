<p align="center"><img src="docs/brand/kurix-logo-light.svg" alt="Kurix" width="240"></p>

# Kurix

**Intelligent Kubernetes Operations**

Kurix is a Kubernetes engineering accelerator. It connects to a cluster, assesses its health, diagnoses operational problems, identifies root causes and recommends (and, with explicit approval, executes) corrective actions.

It is built for DevOps, SRE and platform engineering teams who today troubleshoot by running a dozen `kubectl` commands and stitching the results together by hand. Kurix runs those investigations for them, through a **web UI** and a **CLI** backed by the same Go engine.

> **Status: Phase 3.** Read-only cluster health with live views, AWS SSO/EKS onboarding, evidence-based root-cause analysis, networking/security/configuration assessments, a multi-cluster view, and Markdown/PDF reports. Kurix does not modify your cluster.

## Prerequisites

Check these before the first `node kurix.cjs ui`. Commands are for Windows PowerShell (open a **new** window after installing so PATH refreshes).

- [ ] **Git**: to clone and update. `winget install --id Git.Git -e`
- [ ] **Node.js 18+**: runs the `kurix.cjs` launcher. `winget install --id OpenJS.NodeJS.LTS -e`
- [ ] **Go 1.24+** (go.mod needs 1.24.7): the launcher builds the engine on first run and after a `git pull` that changed code. `winget install --id GoLang.Go -e`
- [ ] **AWS CLI v2** *(EKS only)*: EKS tokens and SSM tunnels. `winget install --id Amazon.AWSCLI -e`
- [ ] **Session Manager plugin** *(private EKS clusters only)*: `winget install --id Amazon.SessionManagerPlugin -e`
- [ ] **AWS access** *(EKS only)*: an AWS SSO (IAM Identity Center) start URL, or a pasted STS session. A read-only role is enough (`ReadOnlyAccess` or `ViewOnlyAccess` + EKS read). For private clusters the role also needs `ssm:StartSession` on the bastion and `ssm:TerminateSession` on its own sessions.
- [ ] **Cluster RBAC**: the identity Kurix uses (EKS access entry, `aws-auth` mapping, or your kubeconfig user) needs read-only access: `get`, `list`, `watch`, plus `get` on `pods/log`. Kurix never writes.
- [ ] **Azure CLI** *(optional, AKS)*: only to create the kubeconfig and credentials for AKS. `winget install --id Microsoft.AzureCLI -e`, then `az aks get-credentials -g <rg> -n <cluster>`
- [ ] **metrics-server** *(optional, in the cluster)*: enables the CPU and memory usage views. Without it those views are empty and everything else works.
- [ ] **kubectl** *(optional)*: not used by Kurix. Handy for running the suggested fixes yourself. `winget install --id Kubernetes.kubectl -e`
- [ ] **A kubeconfig** *(only if you skip Connect AWS)*: Kurix uses your current context. No cluster? Run `node kurix.cjs ui --demo`.

Verify:

```powershell
git --version; node --version; go version
aws --version; session-manager-plugin --version   # EKS only
```

---

## Quick start

```bash
git clone https://github.com/magnuscloud/kurix && cd kurix
node kurix.cjs ui --demo        # try it with a built-in sample cluster
node kurix.cjs ui               # your current kubeconfig context
```

`ui` opens Kurix in your browser at http://127.0.0.1:9100 (from WSL, your Windows browser). Already set up? Update and start:

```bash
git pull; node kurix.cjs ui
```

The first run (and the first run after a `git pull` that changed the code) builds the engine, so you need **Go 1.24+** and **Node.js 18+** on your PATH. After that, start-up is instant.

No kubeconfig yet? Use **Connect AWS** in the UI (see [below](#connect-amazon-eks-through-aws-sso)): sign in with AWS SSO and Kurix finds your EKS clusters and sets up access.

Tearing down a test cluster: `eksctl delete cluster` needs to reach the Kubernetes API, so turn public endpoint access back on first (`eksctl utils update-cluster-vpc-config --cluster <name> --public-access=true --approve`), or the delete fails with "cannot list Kubernetes Services … no such host".

---

## Desktop shortcut

`node kurix.cjs ui` starts Kurix and opens your browser by itself, so a shortcut only has to run it from the repo folder.

**Windows (PowerShell).** Run this once from the repo folder. It puts a **Kurix** icon on your Desktop:

```powershell
$repo = (Get-Location).Path
$lnk  = Join-Path ([Environment]::GetFolderPath("Desktop")) "Kurix.lnk"
$sh   = (New-Object -ComObject WScript.Shell).CreateShortcut($lnk)
$sh.TargetPath       = "cmd.exe"
$sh.Arguments        = '/k node kurix.cjs ui'
$sh.WorkingDirectory = $repo
$sh.IconLocation     = "$repo\docs\brand\kurix.ico,0"
$sh.Description      = "Kurix - Intelligent Kubernetes Operations"
$sh.Save()
```

The icon is `docs/brand/kurix.ico` in the repo, so keep the repo where it is (move it and you re-run the snippet). If the icon still looks blank, press F5 on the Desktop or run `ie4uinit.exe -show` to refresh the icon cache. Re-running the snippet safely overwrites the old shortcut.

Double-click it: a terminal window opens, Kurix starts and the browser opens at http://127.0.0.1:9100. Close the terminal window to stop Kurix. The first launch after an update takes longer while the engine is rebuilt.

- To update on every launch, change the arguments to `/k git pull ^& node kurix.cjs ui`.
- For the demo cluster, add `--demo` (`/k node kurix.cjs ui --demo`).
- Prefer a taskbar pin? Right-click the shortcut, then **Show more options**, then **Pin to taskbar**.
- If you see "node is not recognized", install Node.js (see [Prerequisites](#prerequisites)) and open a new window.

**macOS.** Create `~/Desktop/Kurix.command` with the lines below, then run `chmod +x ~/Desktop/Kurix.command`. Double-click opens Terminal and starts Kurix.

```bash
#!/bin/bash
cd "/path/to/kurix" && node kurix.cjs ui
```

**Linux.** Create `~/Desktop/kurix.desktop` (then right-click, **Allow launching**):

```ini
[Desktop Entry]
Type=Application
Name=Kurix
Exec=node kurix.cjs ui
Path=/path/to/kurix
Terminal=true
```

**WSL.** Make the shortcut target `wsl.exe` with arguments `--cd /path/to/kurix -e node kurix.cjs ui` instead of `cmd.exe`.

---

## Connect Amazon EKS through AWS SSO

Kurix can set up cluster access for you, in the same way as Wayfinder: sign in once with your organisation's AWS SSO (IAM Identity Center), and Kurix

1. lists the **AWS accounts and roles** your sign-in can use (you pick the role per account; a read-only one is enough),
2. scans every account and enabled region (or the regions you name) to find **which accounts have EKS clusters**,
3. **discovers the clusters** (version, status, public or private endpoint, whether your SSO role has an EKS access entry) and, for private clusters, **bastion hosts** reachable through AWS Systems Manager,
4. **configures access**: one kubeconfig context per cluster, plus an SSM port-forward tunnel through the bastion for private endpoints, which Kurix opens itself when you connect.

### Prerequisites (where Kurix runs)

| Tool | Needed for | Windows (PowerShell) |
|---|---|---|
| AWS CLI **v2** | EKS tokens (`aws eks get-token`) and SSM tunnels | `winget install --id Amazon.AWSCLI -e` |
| Session Manager plugin | Tunnels to private clusters | `winget install --id Amazon.SessionManagerPlugin -e` |

Open a new PowerShell window after installing. Sign-in and discovery work without them (Kurix calls AWS directly); connecting to a cluster needs them. The **Connect AWS** page checks both. Kurix also looks in the installers' default folders if they are not on PATH yet.

### In the UI

```powershell
node kurix.cjs ui
```

Open **Connect AWS** (also linked from the "No cluster connected" page):

1. **Sign in to AWS**, either way (or both):
   - **AWS SSO**: enter your start URL (e.g. `https://my-org.awsapps.com/start`) and the Identity Center region, then approve the code in the browser tab that opens.
   - **Paste STS credentials**: paste the temporary keys from your access portal's "Access keys" page (PowerShell, bash, cmd or credentials-file lines) or the JSON from `aws sts get-session-token`. Kurix checks them with `sts:GetCallerIdentity` and keeps them in `~/.kurix/aws/credentials` (readable only by you). Paste fresh ones when they expire.
2. **Choose accounts and roles**: untick accounts to skip, pick the role, and choose every enabled region or a list.
3. **Discover**: a progress bar shows accounts and regions scanned. Results are grouped by account, with endpoint type, access entry, recommended access and the best bastion candidates (with their SSM status).
4. **Configure**: pick Direct or SSM tunnel and a bastion per cluster (or type another instance ID), then **Configure**, and **Connect**. The topbar's cluster picker switches between contexts at any time.

### From the CLI

```powershell
node kurix.cjs aws login --start-url https://my-org.awsapps.com/start --region eu-west-1
node kurix.cjs aws sts --name sandbox --file keys.txt            # or pasted STS credentials (stdin without --file)
node kurix.cjs aws accounts --role 111122223333=ReadOnlyAccess    # optional: choose roles, --only / --skip accounts
node kurix.cjs aws discover                                       # or --regions eu-west-1,us-east-1
node kurix.cjs aws configure --all                                # or name clusters; --bastion <cluster>=i-0123...
node kurix.cjs contexts
node kurix.cjs health --context "acme-prod/eu-west-1/payments"   # opens the SSM tunnel if the cluster needs one
```

To use the same contexts with kubectl:

```powershell
$env:KUBECONFIG = "$HOME\.kurix\kubeconfig"
node kurix.cjs tunnel "acme-prod/eu-west-1/payments"              # private clusters: keep this running in another window
kubectl --context "acme-prod/eu-west-1/payments" get nodes
```

### How bastion hosts are found

For a cluster whose API endpoint is private (or public but limited to some networks), Kurix lists the region's EC2 instances and their SSM agent status (read-only) and ranks candidates:

1. tagged `kurix:bastion=true` (set this tag to choose one explicitly),
2. a Name or tag containing `bastion` or `jump`,
3. otherwise any instance in the cluster's VPC with an online SSM agent that is not a worker node.

Instances in the cluster's VPC, with SSM `Online` and running, rank first. The tunnel is `aws ssm start-session --document-name AWS-StartPortForwardingSessionToRemoteHost` to the API server on port 443, on a fixed local port per cluster (from 16443). The kubeconfig points at `https://127.0.0.1:<port>` with `tls-server-name` set to the real endpoint, so the certificate is still verified. No SSH keys and no inbound ports.

### What Kurix stores, and what it needs

| File | Contents |
|---|---|
| `~/.kurix/kubeconfig` | Contexts named `<account>/<region>/<cluster>`. Tokens come from `kurix aws token`, which runs `aws eks get-token` |
| `~/.kurix/cache/eks-tokens/` | EKS tokens reused until a minute before they expire (about 15 minutes), so each command skips the AWS CLI's 1–2 s start. Cleared on sign-out and new credentials |
| `~/.kurix/aws/credentials` | Pasted STS credentials only, readable only by you |
| `~/.kurix/aws/config` | An `[sso-session kurix]` and one profile per account and role. No secrets |
| `~/.kurix/aws/setup.json` | Start URL, chosen roles, discovered accounts, clusters and bastions. No secrets |
| `~/.aws/sso/cache/<sha1("kurix")>.json` | The SSO token, cached where the AWS CLI caches it, so one sign-in serves Kurix and the AWS CLI |

Your own `~/.aws/config` and `~/.kube/config` are never read for AWS or changed, and access keys in your shell are ignored. Set `KURIX_HOME` to keep Kurix's files somewhere else.

AWS permissions used by the chosen role (all covered by `ReadOnlyAccess` or `ViewOnlyAccess` + EKS read): `ec2:DescribeRegions`, `eks:ListClusters`, `eks:DescribeCluster`, `eks:ListAccessEntries`, `ec2:DescribeInstances`, `ssm:DescribeInstanceInformation`; to connect, `ssm:StartSession` on the bastion (and `ssm:TerminateSession` on your own sessions, so tunnels Kurix closes do not stay Active), and a Kubernetes RBAC mapping (EKS access entry or `aws-auth`) for the role.

**FinOps live prices** (optional, both read-only and covered by `ReadOnlyAccess`): `pricing:GetProducts` (the AWS Price List, always called in us-east-1) for On-Demand prices and `ec2:DescribeSpotPriceHistory` for Spot nodes. Kurix asks once per instance type and region and keeps the answer for 24 hours in `$KURIX_HOME/finops-prices.json`, so it adds a handful of calls a day, not one per page view. If the role may not call them, or the cluster was not added with Connect AWS, Kurix uses its built-in us-east-1 price table (with a regional factor) and says so on the Pricing page. Azure prices come from the public Azure Retail Prices API and need no sign-in.

Price order: live price (cached 24 h), then the last live price Kurix saved (shown with its date), then the built-in table (`internal/finops/prices.json`, shown with its date), then an estimate from vCPU and memory. Before a release run `make refresh-prices` (`go run ./cmd/refreshprices`, needs AWS credentials with `pricing:GetProducts`; `-dry-run` shows changes without writing) to refresh that table.

---

## Vision

Kurix is positioned as an **intelligent Kubernetes operations platform**: Web UI, CLI, diagnostics, root cause analysis, cluster health, AI assistance and approval-based remediation. AI is a capability within the platform, not the whole product.

The centrepiece is **Root Cause Analysis (RCA)**. An engineer reports *"my application is unavailable in the dev cluster"*, selects the workload, and Kurix investigates: container restarts, logs, configuration, recent rollouts and events. It then produces a report with the problem, the evidence, the probable root cause and a recommended action.

Two principles guide the design:

1. **Evidence first.** Diagnoses are built from real Kubernetes state: events, logs, resource specs and status. When AI is added, it explains that evidence; it never invents a root cause.
2. **Humans approve every change.** Every write operation (restart, scale, rollback, delete, apply) requires explicit approval, and is auditable.

### Capabilities (target)

| # | Capability | Examples |
|---|---|---|
| 1 | Cluster health assessment | Node readiness and pressure, pod status and restarts, namespace health, deployment availability, resource utilisation |
| 2 | Workload troubleshooting | CrashLoopBackOff, ImagePullBackOff, Pending, OOMKilled, failed rollouts, failing probes, scheduling failures |
| 3 | Networking diagnostics | Service endpoints, DNS, Ingress, NetworkPolicy analysis, service-to-service connectivity |
| 4 | Log and event analysis | Collect logs and events, find recurring errors, correlate with failures, summarise |
| 5 | Configuration and security | Requests/limits, privileged and root containers, RBAC, quotas, SecurityContext, NetworkPolicy coverage |
| 6 | Automated remediation | Restart, scale, delete stuck pods, roll back, generate corrected YAML, all approval-gated |

## Roadmap

| Phase | Focus | Deliverables | Status |
|---|---|---|---|
| **1 – MVP** | Visibility | Cluster health, nodes, pods, deployments, events with live updates (Web UI + CLI, read-only) | ✅ Done |
| 1 – Onboarding | Access | AWS SSO sign-in, EKS cluster discovery, private clusters through a bastion | ✅ Done |
| 2 – Diagnostics & RCA | Evidence and cause | Logs, events, status, rollout diff and related objects; deterministic rules with confidence and cited evidence; suggested fixes | ✅ Done |
| 2 – Reports | Sharing | Exportable PDF / Markdown cluster health and RCA report | ✅ Done |
| 2 – "Explain this" | Early AI | AI summary grounded only in the RCA evidence bundle; the interface is in place, hidden until an AI endpoint is configured | Interface ready |
| 3 – Assessments | Breadth | Networking, security/RBAC and configuration assessments (37 checks with cited evidence); multi-cluster view | ✅ Done |
| 4 – AI assistant | Assistance | Full natural-language troubleshooting assistant over the evidence | Planned |
| 5 – Automation | Remediation | Approval-based remediation with an audit log | Planned |

---

## Root-cause analysis

Open **Root cause** in the UI (or *Find root cause* on any failing workload), or run `kurix rca <namespace>/<workload>`. Kurix works in four steps, and every conclusion points back to real cluster data:

1. **Detect.** The workload's pods and status show the symptom (CrashLoopBackOff, OOMKilled, ImagePullBackOff, Pending, ...).
2. **Collect evidence.** The current and previous container logs, with the error lines picked out; the Warning events; pod and container status (exit codes, OOM, probe failures); the rollout history with a diff of what the latest revision changed (image, env vars, ConfigMap and Secret references, resources, probes); and related objects (Services and their endpoints, referenced ConfigMaps, the *names* of a Secret's keys, volume claims, the node, and any host the logs mention, looked up against the cluster's Services).
3. **Match rules.** Deterministic rules test hypotheses against that evidence. For example: *the logs show `no such host` for `payments-db-v2`, no such Service exists, and the last rollout changed `DB_HOST` to it*, so the probable cause is a bad DB endpoint from the latest deploy (High confidence). Each cause cites the exact log lines, events or diff entries it rests on. If nothing matches, the verdict is **unknown**: Kurix does not guess.
4. **Recommend.** Each cause carries suggested fixes, such as `kubectl rollout undo ... --to-revision=3`. They are text only; Kurix never runs them (approval-based remediation is Phase 5).

Rules cover image pulls (bad tag, credentials, network, a tag changed by the rollout), missing ConfigMaps/Secrets/keys, OOMKilled (including a limit lowered by the rollout), scheduling (requests, selectors, taints, pod limits), volume claims, quota/admission, unreachable dependencies (DNS, missing Service, no ready endpoints, wrong port), application startup errors, exit codes 126/127/139, node problems and evictions, failing probes, and stuck rollouts.

No AI is involved. **Explain this** is an optional extension point (`internal/explain`): a provider receives only the RCA evidence bundle, so it can restate the findings but not invent causes. The button stays hidden until an AI endpoint is configured; none is bundled.

```bash
kurix rca application-dev/payment-service          # table output with causes, evidence and fixes
kurix rca analytics/job/ledger-reconcile-29071440   # <namespace>/<kind>/<name>
kurix rca application-dev/payment-service -o md     # or -o json
kurix report --format pdf --out kurix-report.pdf    # cluster health + RCA of every failing workload
kurix report application-dev/payment-service        # one workload's RCA as Markdown
```

In `--demo` mode the sample cluster has a story for each rule family: a bad `DB_HOST` shipped in the latest rollout (`payment-service`), a halved memory limit (`notification-worker`), an image tag typo (`report-generator`), a renamed Secret key (`checkout-service`), a request no node fits (`spark-driver`), and a Job whose failure no rule explains (`ledger-reconcile-*`), which shows the *unknown* verdict.

## Assessments and the multi-cluster view

**Networking** and **Security** in the UI (or `kurix assess`) run 37 read-only checks, each finding citing the fields or events it is based on:

| Area | What Kurix checks |
|---|---|
| Networking | Service selectors that match no pod, Services with no ready endpoints, target ports the pods do not expose, LoadBalancers with no address or open to every source, cluster DNS (kube-dns) down or single-replica, Ingress backends that are missing, use a wrong port or have no endpoints, unknown IngressClasses, missing TLS Secrets, conflicting host/path, namespaces without NetworkPolicy, policies that select nothing, Services cut off by deny-all policies |
| Security and RBAC | Privileged containers, host network/PID/IPC, hostPath (root and runtime sockets are High), dangerous capabilities, root UID, non-root not enforced, Restricted baseline gaps, workloads running with cluster-admin, cluster-admin and wildcard grants, cluster-wide Secret read, escalate/bind/impersonate, bindings to anonymous or all users |
| Configuration | Missing requests and memory limits (LimitRange defaults count), Service backends without a readiness probe, `latest`/untagged images, namespaces without a ResourceQuota, quotas at 90% or full, namespaces without a Pod Security `enforce` level |

System namespaces (`kube-*`, `*-system`) and the platform's own RBAC are left out unless you tick *System namespaces* (`--include-system`). TLS Secrets are checked for existence only.

**Clusters** (or `kurix clusters`) shows every context side by side: status, nodes, pods, health findings and assessment counts. *Scan all clusters* reads each one in the background, reusing open connections and opening (then closing) SSM tunnels for private EKS clusters; it never switches the cluster you are using. *Open* switches to a cluster.

```bash
kurix assess                                    # all areas
kurix assess --area security -o json            # one area, machine-readable
kurix clusters                                  # every context, side by side
kurix report --scope assessment --format pdf --out assessment.pdf
```

The health report (`kurix report`, *Export* in the UI) now includes the assessment. In `--demo` mode the sample cluster has a finding for almost every check, and the Clusters page shows two more synthetic clusters: a hardened staging cluster that passes everything and a production cluster with a NotReady node and a privileged log shipper.

---

## Resource explorer

The **Explorer** tab is a k9s-style browser, read-only. It lists every resource type the cluster serves, custom resources (CRDs) included, grouped by API group, with the same columns `kubectl get` shows (tick **Wide** for the extra ones). Filter by namespace, search any column, and open any object for a **Describe** view (status, conditions, containers, related pods, events), its **YAML** (Secret values are never shown, only their sizes; `managedFields` are hidden unless asked for), and, for pods, live **Logs**: follow, previous container, timestamps, tail size, search or filter, download.

Built for slow private clusters: types are discovered once and cached for two minutes, each list is one page of 500 read on demand ("Load more"; a search reads further pages server-side, up to 5,000 objects), no informers are started for these types, and log streams are capped at eight at a time. Exec, port-forward and edits are not part of Kurix yet; they arrive with approval-based remediation.

| Endpoint | Returns |
| --- | --- |
| `/api/v1/explore/types` | Every resource type served |
| `/api/v1/explore/list?type=&namespace=&q=&limit=&continue=` | One page of objects as a table |
| `/api/v1/explore/describe?type=&namespace=&name=` | Describe view |
| `/api/v1/explore/yaml?type=&namespace=&name=&managed=1` | The object as YAML |
| `/api/v1/logs?namespace=&pod=&container=&follow=1&previous=1&timestamps=1&tail=` | Log stream (Server-Sent Events) |

## Architecture

```
┌──────────────────────────┐   ┌──────────────────────────┐
│   Web UI (React + TS)    │   │       CLI (Cobra)        │
└────────────┬─────────────┘   └────────────┬─────────────┘
             │ HTTP/JSON (read-only)        │ in-process
┌────────────▼──────────────────────────────▼─────────────┐
│                   Kurix Engine (Go)                     │
│  API server · Inspector (Phase 1)                       │
│  Diagnostic orchestrator · Rule engine · RCA (Phase 2+) │
└────────────┬────────────────────────────────────────────┘
             │ client-go (kubeconfig or in-cluster SA, bounded by RBAC)
┌────────────▼────────────────────────────────────────────┐
│     Kubernetes clusters: EKS · AKS · GKE · on-prem      │
└─────────────────────────────────────────────────────────┘
```

| Component | Technology |
|---|---|
| Core engine | Go 1.24 |
| Kubernetes integration | client-go |
| CLI | Cobra |
| Frontend | React 19 + TypeScript, Vite |
| Metrics (Phase 2+) | Metrics Server / Prometheus |
| Logs (Phase 2+) | Kubernetes API / Loki |
| AI explanations (Phase 2+) | Pluggable LLM integration |
| Packaging | Single binary with embedded UI, Docker image, Kubernetes manifest (Helm planned) |
| Authentication | Kubernetes RBAC / cloud IAM via kubeconfig |

See [docs/architecture.md](docs/architecture.md) for the code layout and design decisions.

---

## Getting started

### Prerequisites

- Go 1.24+
- Node.js 22+ (only to build the UI)
- A kubeconfig with read access to a cluster, **or** use `--demo` to try Kurix with a built-in synthetic cluster

### The launcher

`kurix.cjs` is a single file with no npm packages, in the same style as Wayfinder's `wayfinder.cjs`. It builds `bin/kurix` when it is missing or older than the source, then runs it.

```bash
node kurix.cjs ui [--port 9100] [--no-browser] [--demo] [--context <name>] [--kubeconfig <file>] [--verbose]
node kurix.cjs health                 # any engine command is passed through
node kurix.cjs pods -n payments --unhealthy
node kurix.cjs build [--force]
node kurix.cjs help
```

The default port is 9100, so Kurix and Wayfinder (9000) can run side by side. The terminal stays quiet apart from the URL and real errors; add `--verbose` to log every API request and cluster error.

### Build with make

> A plain `go build` embeds whatever is already in `web/dist`. Use `make build` (or the launcher) so the UI is rebuilt too; otherwise new pages such as **Root cause** are missing.

```bash
make build          # builds the UI and a single binary at bin/kurix with the UI embedded
make build-go       # Go binary only (API works; UI shows a notice if not built)
```

### Try it without a cluster

```bash
make demo           # http://127.0.0.1:8080, synthetic data with common failure modes
./bin/kurix health --demo
```

### Use with a real cluster

Kurix uses your current kubeconfig context by default (`$KUBECONFIG` or `~/.kube/config`).

```bash
./bin/kurix serve                                  # web UI at http://127.0.0.1:8080
./bin/kurix serve --context my-eks-dev --addr 127.0.0.1:9090
```

### CLI

```bash
kurix health                      # overall assessment with findings
kurix nodes                       # readiness, pressure conditions, capacity
kurix pods -n payments            # pods in one namespace (default: all)
kurix pods --unhealthy            # only pods that need attention
kurix deployments                 # availability per deployment
kurix events -w --limit 20        # most recent Warning events
kurix rca payments/checkout       # probable root cause, with evidence and fixes
kurix assess --area network       # networking, security or config checks with evidence
kurix clusters                    # every context: health and assessment side by side
kurix report --format pdf --out report.pdf   # exportable health, RCA and assessment report
kurix health -o json              # machine-readable output for any command
kurix version
```

Global flags: `--kubeconfig`, `--context`, `-o table|json` (`rca` also takes `md`), `--timeout`, `--demo`.

### Live updates

The UI updates as the cluster changes. The engine watches nodes, pods, deployments and events with client-go informers (one LIST, then WATCH) and tells the browser which kinds changed over a Server-Sent Events stream; the open view re-fetches within about a second, rows whose status changed flash briefly, and a **Live** indicator shows the stream is connected. If the stream is unavailable the UI falls back to refreshing every 30 seconds. Watching needs only the `watch` verb, so Kurix stays read-only. In `--demo` mode the sample cluster changes every few seconds so you can see this in action.

### REST API

All endpoints are `GET`. Any other method returns `405`, except the local setup API below.

| Endpoint | Description |
|---|---|
| `/api/v1/info` | Version and mode |
| `/api/v1/health` | Cluster health summary, namespaces and findings |
| `/api/v1/nodes` | Nodes |
| `/api/v1/pods?namespace=` | Pods |
| `/api/v1/deployments?namespace=` | Deployments |
| `/api/v1/events?namespace=&type=Warning&limit=` | Events, newest first |
| `/api/v1/watch` | Live change stream (Server-Sent Events): which kinds changed, no cluster data |
| `/api/v1/rca?namespace=&kind=&name=` | Root-cause analysis of one workload (`kind` optional) |
| `/api/v1/report?format=md\|pdf[&namespace=&kind=&name=]` | Download the health report with RCAs and the assessment, or one workload's RCA |
| `/api/v1/report?format=md\|pdf&scope=assessment[&area=&system=1]` | Download the assessment report |
| `/api/v1/assess?[area=network\|security\|config][&system=1]` | Networking, security and configuration findings with evidence |
| `/api/v1/clusters[?scan=1]` | Every context's health and assessment summary; `scan=1` starts a background scan |
| `/healthz` | Liveness |

The **setup API** (`/api/v1/setup/...`: AWS sign-in, discovery, writing kubeconfig, switching context) is mounted only when Kurix listens on a loopback address. It accepts requests only with a loopback `Host`, and its `POST`s need an `X-Kurix-Request: 1` header and a JSON body, which other websites cannot send. It writes Kurix's own files on your machine, never to a cluster.

### Run inside a cluster

```bash
make docker IMAGE=<registry>/kurix:0.1.0 && docker push <registry>/kurix:0.1.0
# edit the image in deploy/kubernetes/kurix.yaml, then:
kubectl apply -f deploy/kubernetes/kurix.yaml
kubectl -n kurix port-forward svc/kurix 8080:80
```

The bundled ClusterRole grants only `get`, `list` and `watch` (plus `get` on `pods/log` for root-cause analysis). It does not grant access to Secrets; see the comment in the manifest.

### Develop

```bash
./bin/kurix serve --demo          # terminal 1: API on :8080
cd web && npm install && npm run dev   # terminal 2: UI on :5173 with hot reload, proxied to :8080
make test                         # Go and UI tests
make lint
```

---

## Security model

- **Read-only by construction.** The engine issues only GET/LIST calls (and reads logs); the HTTP server rejects all non-GET methods; the in-cluster role has no write verbs. RCA fixes are suggestions only.
- **Secret values never leave the cluster.** Root-cause analysis lists only the *names* of a Secret's keys; env vars from Secrets appear as references, and values whose names look sensitive (passwords, tokens) or URLs with credentials are masked even when they come from a ConfigMap or plain env.
- **Bounded by your RBAC.** Kurix acts with the identity in your kubeconfig (or its service account), so it can never see more than you can.
- **Local by default.** `kurix serve` binds to `127.0.0.1`. Expose it deliberately, behind your own authentication, if you need to. The AWS setup API is only offered on loopback addresses.
- **No stored secrets.** AWS access uses short-lived SSO role credentials held in memory and EKS tokens from `aws eks get-token`; the only secret on disk is the SSO token in the AWS CLI's own cache. Nothing secret is ever written to the repository.
- **Future writes are approval-gated.** Remediation (Phase 5) will be a separate, opt-in module with its own RBAC role, explicit per-action approval and an audit log.

## Repository layout

```
kurix.cjs            Launcher: node kurix.cjs ui (builds on demand, opens the browser)
test/                Launcher tests (node:test)
cmd/kurix/           CLI entrypoint
internal/cli/        Cobra commands and table output
internal/api/        Read-only HTTP API and UI serving
internal/inspect/    Engine: reads cluster state and classifies health
internal/rca/        Root-cause analysis: evidence collection, rule engine, suggested fixes
internal/report/     Markdown and PDF health/RCA reports
internal/explain/    Optional "Explain this" provider interface (none bundled)
internal/kube/       client-go configuration (kubeconfig / in-cluster)
internal/onboard/    AWS SSO sign-in, account/role listing, EKS and bastion discovery, kubeconfig and SSM tunnels
internal/connect/    Current connection: context switching and tunnels
internal/setupapi/   Local setup API for the Connect AWS page
internal/demo/       Synthetic sample cluster for demos and development
internal/version/    Build metadata
web/                 React + TypeScript UI (embedded into the binary)
deploy/kubernetes/   In-cluster manifest with read-only RBAC
docs/                Architecture notes
```
