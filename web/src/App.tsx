import { BrowserRouter, Navigate, Route, Routes } from "react-router-dom";
import { Layout } from "./components/Layout";
import { Assessment } from "./pages/Assessment";
import { Clusters } from "./pages/Clusters";
import { FinOpsNamespaces, FinOpsNodes, FinOpsOpportunities, FinOpsOverview, FinOpsPricing } from "./pages/FinOps";
import { Deployments } from "./pages/Deployments";
import { Diagnose } from "./pages/Diagnose";
import { Events } from "./pages/Events";
import { Explorer } from "./pages/Explorer";
import { ResourceDetail } from "./pages/ResourceDetail";
import { NamespaceDetail } from "./pages/NamespaceDetail";
import { Namespaces } from "./pages/Namespaces";
import { Nodes } from "./pages/Nodes";
import { Overview } from "./pages/Overview";
import { Pods } from "./pages/Pods";
import { RCA } from "./pages/RCA";
import { Setup } from "./pages/Setup";

export function App() {
  return (
    <BrowserRouter>
      <Routes>
        <Route element={<Layout />}>
          <Route index element={<Overview />} />
          <Route path="namespaces" element={<Namespaces />} />
          <Route path="namespaces/:name" element={<NamespaceDetail />} />
          <Route path="nodes" element={<Nodes />} />
          <Route path="pods" element={<Pods />} />
          <Route path="deployments" element={<Deployments />} />
          <Route path="events" element={<Events />} />
          <Route path="explore" element={<Explorer />} />
          <Route path="explore/:type" element={<Explorer />} />
          <Route path="explore/:type/:name" element={<ResourceDetail />} />
          <Route path="explore/:type/:ns/:name" element={<ResourceDetail />} />
          <Route path="rca" element={<Diagnose />} />
          <Route path="rca/:ns/:kind/:name" element={<RCA />} />
          <Route
            path="network"
            element={
              <Assessment
                key="network"
                title="Networking"
                subtitle="Services and endpoints, cluster DNS, Ingress and NetworkPolicy"
                areas={[{ area: "network", label: "Networking" }]}
              />
            }
          />
          <Route
            path="security"
            element={
              <Assessment
                key="security"
                title="Security and configuration"
                subtitle="Privileged and root containers, host access, RBAC, resource limits, probes, quotas and Pod Security"
                areas={[
                  { area: "security", label: "Security and RBAC" },
                  { area: "config", label: "Configuration" },
                ]}
              />
            }
          />
          <Route path="finops" element={<FinOpsOverview />} />
          <Route path="finops/namespaces" element={<FinOpsNamespaces />} />
          <Route path="finops/namespaces/:name" element={<FinOpsNamespaces />} />
          <Route path="finops/nodes" element={<FinOpsNodes />} />
          <Route path="finops/opportunities" element={<FinOpsOpportunities />} />
          <Route path="finops/pricing" element={<FinOpsPricing />} />
          <Route path="clusters" element={<Clusters />} />
          <Route path="setup" element={<Setup />} />
          <Route path="*" element={<Navigate to="/" replace />} />
        </Route>
      </Routes>
    </BrowserRouter>
  );
}
