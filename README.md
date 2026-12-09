# Kurix

**Intelligent Kubernetes Operations**

Kurix is a Kubernetes engineering accelerator. It connects to a cluster, assesses its health, diagnoses operational problems, identifies root causes and recommends (and, with explicit approval, executes) corrective actions.

It is built for DevOps, SRE and platform engineering teams who today troubleshoot by running a dozen `kubectl` commands and stitching the results together by hand. Kurix runs those investigations for them, through a **web UI** and a **CLI** backed by the same Go engine.

> **Status: Phase 1 (MVP).** Read-only cluster health, nodes, pods, deployments and events. Kurix does not modify your cluster.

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
| 1 – Onboarding | Access | AWS SSO sign-in, EKS cluster discovery, private clusters through a bastion | 🚧 In progress |
| 2 – Diagnostics & RCA | Evidence and cause | CrashLoopBackOff, OOMKilled, Pending, image and probe failures, with log and event correlation; every finding carries its evidence and a probable root cause | Next |
| 2 – "Explain this" | Early AI | AI summary of findings in plain language, grounded only in the collected evidence (pluggable LLM) | Next |
| 2 – Reports | Sharing | Exportable PDF / Markdown cluster health and RCA report | Next |
| 3 – Assessments | Breadth | Networking and security assessments; multi-cluster view | Planned |
| 4 – AI assistant | Assistance | Full natural-language troubleshooting assistant over the evidence | Planned |
| 5 – Automation | Remediation | Approval-based remediation with an audit log | Planned |

---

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
kurix health -o json              # machine-readable output for any command
kurix version
```

Global flags: `--kubeconfig`, `--context`, `-o table|json`, `--timeout`, `--demo`.

### Live updates

The UI updates as the cluster changes. The engine watches nodes, pods, deployments and events with client-go informers (one LIST, then WATCH) and tells the browser which kinds changed over a Server-Sent Events stream; the open view re-fetches within about a second, rows whose status changed flash briefly, and a **Live** indicator shows the stream is connected. If the stream is unavailable the UI falls back to refreshing every 30 seconds. Watching needs only the `watch` verb, so Kurix stays read-only. In `--demo` mode the sample cluster changes every few seconds so you can see this in action.

### REST API

All endpoints are `GET`. Any other method returns `405`.

| Endpoint | Description |
|---|---|
| `/api/v1/info` | Version and mode |
| `/api/v1/health` | Cluster health summary, namespaces and findings |
| `/api/v1/nodes` | Nodes |
| `/api/v1/pods?namespace=` | Pods |
| `/api/v1/deployments?namespace=` | Deployments |
| `/api/v1/events?namespace=&type=Warning&limit=` | Events, newest first |
| `/api/v1/watch` | Live change stream (Server-Sent Events): which kinds changed, no cluster data |
| `/healthz` | Liveness |

### Run inside a cluster

```bash
make docker IMAGE=<registry>/kurix:0.1.0 && docker push <registry>/kurix:0.1.0
# edit the image in deploy/kubernetes/kurix.yaml, then:
kubectl apply -f deploy/kubernetes/kurix.yaml
kubectl -n kurix port-forward svc/kurix 8080:80
```

The bundled ClusterRole grants only `get`, `list` and `watch`.

### Develop

```bash
./bin/kurix serve --demo          # terminal 1: API on :8080
cd web && npm install && npm run dev   # terminal 2: UI on :5173 with hot reload, proxied to :8080
make test                         # Go and UI tests
make lint
```

---

## Security model

- **Read-only by construction in Phase 1.** The engine issues only GET/LIST calls; the HTTP server rejects all non-GET methods; the in-cluster role has no write verbs.
- **Bounded by your RBAC.** Kurix acts with the identity in your kubeconfig (or its service account), so it can never see more than you can.
- **Local by default.** `kurix serve` binds to `127.0.0.1`. Expose it deliberately, behind your own authentication, if you need to.
- **Future writes are approval-gated.** Remediation (Phase 5) will be a separate, opt-in module with its own RBAC role, explicit per-action approval and an audit log.

## Repository layout

```
kurix.cjs            Launcher: node kurix.cjs ui (builds on demand, opens the browser)
test/                Launcher tests (node:test)
cmd/kurix/           CLI entrypoint
internal/cli/        Cobra commands and table output
internal/api/        Read-only HTTP API and UI serving
internal/inspect/    Engine: reads cluster state and classifies health
internal/kube/       client-go configuration (kubeconfig / in-cluster)
internal/demo/       Synthetic sample cluster for demos and development
internal/version/    Build metadata
web/                 React + TypeScript UI (embedded into the binary)
deploy/kubernetes/   In-cluster manifest with read-only RBAC
docs/                Architecture notes
```
