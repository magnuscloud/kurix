/** Shown when the engine started without a reachable cluster configuration. */
export function NoCluster({ reason }: { reason?: string }) {
  return (
    <section className="page">
      <div className="card onboarding">
        <h1>No cluster connected</h1>
        <p>
          Kurix is running, but it could not find a Kubernetes cluster to connect to. It reads clusters from your
          kubeconfig, the same file <code>kubectl</code> uses.
        </p>
        {reason && <p className="muted small">Details: {reason}</p>}

        <h2>Try it with the sample cluster</h2>
        <p>Stop Kurix (Ctrl+C) and start it with built-in sample data:</p>
        <pre>node kurix.cjs ui --demo</pre>

        <h2>Connect a real cluster</h2>
        <p>Set up access the way you normally would for kubectl, then start Kurix again. For example:</p>
        <pre>
          {`aws eks update-kubeconfig --name <cluster> --region <region>      # Amazon EKS
az aks get-credentials --resource-group <group> --name <cluster>   # Azure AKS
gcloud container clusters get-credentials <cluster> --region <region>  # Google GKE`}
        </pre>
        <p>Or point Kurix at a specific kubeconfig file or context:</p>
        <pre>{`node kurix.cjs ui --kubeconfig C:\\path\\to\\config
node kurix.cjs ui --context <context-name>`}</pre>
        <p className="muted small">Kurix is read-only and never changes your cluster.</p>
      </div>
    </section>
  );
}
