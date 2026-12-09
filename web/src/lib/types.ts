// Types mirror the JSON returned by the Go engine (internal/inspect/types.go).

export type Status = "Healthy" | "Warning" | "Critical" | "Unknown";

export interface Finding {
  severity: Status;
  kind: string;
  name: string;
  message: string;
}

export interface NamespaceHealth {
  name: string;
  status: Status;
  pods: number;
  unhealthyPods: number;
  deployments: number;
  unavailableDeployments: number;
}

export interface ClusterHealth {
  context: string;
  server: string;
  version: string;
  status: Status;
  generatedAt: string;
  nodes: { total: number; ready: number; notReady: number; pressure: number; cordoned: number };
  pods: {
    total: number;
    running: number;
    pending: number;
    succeeded: number;
    failed: number;
    unhealthy: number;
    restarts: number;
  };
  deployments: { total: number; available: number; degraded: number; unavailable: number };
  namespaces: NamespaceHealth[];
  warningEvents: number;
  findings: Finding[];
}

export interface NodeInfo {
  name: string;
  status: Status;
  ready: boolean;
  roles: string[];
  unschedulable: boolean;
  conditions: string[];
  kubeletVersion: string;
  osImage: string;
  internalIP: string;
  cpuCapacity: string;
  memoryCapacity: string;
  cpuAllocatable: string;
  memoryAllocatable: string;
  podCount: number;
  createdAt: string;
}

export interface ContainerInfo {
  name: string;
  image: string;
  ready: boolean;
  state: string;
  reason?: string;
  restartCount: number;
  lastTerminationReason?: string;
}

export interface PodInfo {
  namespace: string;
  name: string;
  status: Status;
  phase: string;
  reason: string;
  ready: string;
  restarts: number;
  node: string;
  podIP: string;
  owner: string;
  containers: ContainerInfo[];
  createdAt: string;
}

export interface DeploymentInfo {
  namespace: string;
  name: string;
  status: Status;
  desired: number;
  ready: number;
  upToDate: number;
  available: number;
  strategy: string;
  images: string[];
  message?: string;
  createdAt: string;
}

export interface EventInfo {
  namespace: string;
  type: string;
  reason: string;
  object: string;
  message: string;
  count: number;
  source: string;
  lastSeen: string;
}

export interface Info {
  name: string;
  version: string;
  readOnly: boolean;
  connected: boolean;
  live?: boolean;
  connectionError?: string;
}
