#!/usr/bin/env bash
# Deploy the RCA fixtures healthy, wait, then break each one with a rollout.
# Usage: test/aks-lab/rca-lab.sh   (current kubectl context; test clusters only)
set -euo pipefail
cd "$(dirname "$0")"
kubectl apply -f rca-lab.yaml
for d in payments-db payment-service notification-worker report-generator checkout-service spark-driver frontend; do
  kubectl -n rca-lab rollout status deploy/$d --timeout=240s
done
kubectl -n rca-lab rollout status sts/legacy-api --timeout=120s
N=rca-lab
kubectl -n $N set env deploy/payment-service DB_HOST=payments-db-v2.rca-lab.svc.cluster.local
kubectl -n $N set resources deploy/notification-worker -c worker --limits=memory=100Mi --requests=memory=64Mi
kubectl -n $N set image deploy/report-generator web=nginx:1.27-alpne
kubectl -n $N patch deploy/checkout-service --type=json -p='[{"op":"replace","path":"/spec/template/spec/containers/0/env/0/valueFrom/secretKeyRef/key","value":"password"}]'
kubectl -n $N set resources deploy/spark-driver -c driver --requests=memory=64Gi
kubectl -n $N patch deploy/frontend --type=json -p='[{"op":"replace","path":"/spec/template/spec/containers/0/readinessProbe/httpGet/path","value":"/healthz"}]'
kubectl -n $N patch sts/legacy-api --type=json -p='[{"op":"replace","path":"/spec/template/spec/containers/0/command","value":["/bin/serve"]}]'
echo "Broken. Wait ~3 minutes for restarts and events, then run: kurix rca rca-lab/<name>"
