import { BrowserRouter, Navigate, Route, Routes } from "react-router-dom";
import { Layout } from "./components/Layout";
import { Deployments } from "./pages/Deployments";
import { Diagnose } from "./pages/Diagnose";
import { Events } from "./pages/Events";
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
          <Route path="nodes" element={<Nodes />} />
          <Route path="pods" element={<Pods />} />
          <Route path="deployments" element={<Deployments />} />
          <Route path="events" element={<Events />} />
          <Route path="rca" element={<Diagnose />} />
          <Route path="rca/:ns/:kind/:name" element={<RCA />} />
          <Route path="setup" element={<Setup />} />
          <Route path="*" element={<Navigate to="/" replace />} />
        </Route>
      </Routes>
    </BrowserRouter>
  );
}
