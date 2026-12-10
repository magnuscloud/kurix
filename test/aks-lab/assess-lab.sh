#!/usr/bin/env bash
# Deploy the Phase 3 assessment fixtures and wait for them.
# Usage: test/aks-lab/assess-lab.sh   (current kubectl context; test clusters only)
# Then: kurix assess   (and kurix assess --include-system to see the platform)
# Expected: NET-01 web-typo, NET-03 web-metrics, NET-05 web-public,
#   NET-08/09/11/12/14 Ingress shop, NET-15 assess-lab, NET-16 allow-frontend,
#   NET-17 billing, SEC-01/04/05 debug-tools, SEC-02/03 node-agent,
#   SEC-08 ci-runner, RBAC-01/02/03/05, CFG-01/02 web, CFG-04 debug-tools,
#   CFG-06 quota pods, CFG-07 assess-lab. Also, correctly: CFG-01/02
#   debug-tools, SEC-06 web/ci-runner/node-agent, SEC-07 on 4 workloads,
#   CFG-03 web, CFG-05 assess-lab. Nothing from kube-system.
# Verified on AKS 1.36 (Azure CNI + Calico) on 2026-12-10: all present,
#   nothing from AKS-managed namespaces or RBAC with default options.
set -euo pipefail
cd "$(dirname "$0")"
kubectl apply -f assess-lab.yaml
for d in web debug-tools ci-runner; do kubectl -n assess-lab rollout status deploy/$d --timeout=240s; done
kubectl -n assess-lab rollout status ds/node-agent --timeout=240s
kubectl -n assess-locked rollout status deploy/billing --timeout=240s
# CFG-06: a quota at 100%, added after billing's pod exists so it is not rejected.
kubectl apply -f - <<'Q'
apiVersion: v1
kind: ResourceQuota
metadata: { name: pods, namespace: assess-locked }
spec: { hard: { pods: "1" } }
Q
sleep 5
echo "Ready. Run: kurix assess"
