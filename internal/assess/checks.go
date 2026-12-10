package assess

// check describes one rule. Needs lists the resources it reads, so a
// permission error marks it skipped instead of passed.
type check struct {
	ID       string
	Area     Area
	Severity Severity
	Title    string
	Why      string
	Needs    []string
}

var checks = []check{
	// Networking.
	{"NET-01", Network, High, "Service selector matches no pods",
		"A Service whose selector matches no pod has no endpoints, so every connection to it fails.", []string{"services", "pods"}},
	{"NET-02", Network, Medium, "Service has no ready endpoints",
		"Pods match the selector but none is ready, so the Service refuses or drops traffic.", []string{"services", "pods"}},
	{"NET-03", Network, High, "Service target port not exposed by its pods",
		"Traffic is forwarded to a port the backing containers do not declare.", []string{"services", "pods"}},
	{"NET-04", Network, Medium, "LoadBalancer has no external address",
		"The cloud load balancer was not provisioned, so the Service is unreachable from outside.", []string{"services"}},
	{"NET-05", Network, Low, "LoadBalancer open to every source address",
		"No internal annotation and no loadBalancerSourceRanges: the load balancer accepts traffic from anywhere.", []string{"services"}},
	{"NET-06", Network, High, "Cluster DNS unavailable",
		"Without a ready kube-dns Service, pods cannot resolve Service names.", []string{"services", "pods"}},
	{"NET-07", Network, Low, "Cluster DNS has a single ready replica",
		"One DNS pod is a single point of failure for every name lookup in the cluster.", []string{"services", "pods"}},
	{"NET-08", Network, High, "Ingress backend Service not found",
		"The Ingress routes to a Service that does not exist, so the controller answers 503.", []string{"ingresses", "services"}},
	{"NET-09", Network, High, "Ingress backend port not on the Service",
		"The Ingress names a Service port that the Service does not define.", []string{"ingresses", "services"}},
	{"NET-10", Network, Medium, "Ingress backend has no ready endpoints",
		"The route exists but nothing behind it is ready to serve.", []string{"ingresses", "services", "pods"}},
	{"NET-11", Network, Medium, "Ingress class not found",
		"No controller claims an Ingress whose class does not exist, or which has no class when there is no default.", []string{"ingresses", "ingressclasses"}},
	{"NET-12", Network, High, "Ingress TLS Secret not found",
		"The controller cannot serve HTTPS for the host without its certificate Secret.", []string{"ingresses"}},
	{"NET-13", Network, Medium, "Host and path claimed by more than one Ingress",
		"Two Ingresses for the same host and path conflict; which one wins depends on the controller.", []string{"ingresses"}},
	{"NET-14", Network, Low, "Ingress has no address",
		"No controller has admitted the Ingress yet.", []string{"ingresses"}},
	{"NET-15", Network, Medium, "Namespace has no NetworkPolicy",
		"Without a NetworkPolicy every pod accepts traffic from every other pod in the cluster.", []string{"networkpolicies", "pods"}},
	{"NET-16", Network, Low, "NetworkPolicy selects no pods",
		"A policy whose podSelector matches nothing has no effect, often because of a label typo.", []string{"networkpolicies", "pods"}},
	{"NET-17", Network, Medium, "Service backends blocked by NetworkPolicy",
		"Every backend of the Service is isolated for ingress and no policy allows any traffic in.", []string{"networkpolicies", "services", "pods"}},

	// Security and RBAC.
	{"SEC-01", Security, High, "Privileged container",
		"A privileged container has full access to the node and can escape to it.", []string{"workloads"}},
	{"SEC-02", Security, High, "Pod shares host namespaces",
		"hostNetwork, hostPID or hostIPC lets the pod see and reach the node's network or processes.", []string{"workloads"}},
	{"SEC-03", Security, High, "hostPath volume",
		"A hostPath mount exposes the node's filesystem to the container.", []string{"workloads"}},
	{"SEC-04", Security, High, "Dangerous Linux capabilities added",
		"Capabilities such as SYS_ADMIN or NET_ADMIN give a container node-level powers.", []string{"workloads"}},
	{"SEC-05", Security, High, "Container runs as root (UID 0)",
		"runAsUser: 0 runs the process as root; a container escape lands as root on the node.", []string{"workloads"}},
	{"SEC-06", Security, Medium, "Non-root not enforced",
		"Neither runAsNonRoot: true nor a non-zero runAsUser is set, so the image decides, and many images run as root.", []string{"workloads"}},
	{"SEC-07", Security, Low, "Container hardening incomplete",
		"allowPrivilegeEscalation: false, drop ALL capabilities, readOnlyRootFilesystem and a seccomp profile are the Restricted Pod Security baseline.", []string{"workloads"}},
	{"SEC-08", Security, High, "Workload runs with cluster-admin rights",
		"Its ServiceAccount is bound to cluster-admin (or a wildcard role) and the token is mounted, so a compromise of the pod is a compromise of the cluster.", []string{"workloads", "clusterrolebindings"}},
	{"RBAC-01", Security, High, "cluster-admin granted",
		"cluster-admin allows every action on every resource; grant it to break-glass identities only.", []string{"clusterrolebindings"}},
	{"RBAC-02", Security, High, "Role grants wildcard access",
		"verbs: [\"*\"] on resources: [\"*\"] is admin access, often granted by accident.", []string{"clusterroles", "clusterrolebindings", "roles", "rolebindings"}},
	{"RBAC-03", Security, Medium, "Role can read Secrets cluster-wide",
		"get/list/watch on secrets across all namespaces exposes every credential in the cluster.", []string{"clusterroles", "clusterrolebindings"}},
	{"RBAC-04", Security, High, "Role can escalate privileges",
		"escalate, bind and impersonate let the holder grant itself any permission.", []string{"clusterroles", "clusterrolebindings", "roles", "rolebindings"}},
	{"RBAC-05", Security, High, "Access granted to anonymous or all users",
		"Bindings to system:anonymous, system:unauthenticated or system:authenticated apply to everyone who can reach the API server.", []string{"clusterrolebindings", "rolebindings"}},

	// Configuration.
	{"CFG-01", Config, Medium, "Resource requests missing",
		"Without CPU and memory requests the scheduler cannot place the pod reliably and it is evicted first under pressure.", []string{"workloads"}},
	{"CFG-02", Config, Medium, "Memory limit missing",
		"Without a memory limit one container can exhaust the node's memory and trigger evictions of others.", []string{"workloads"}},
	{"CFG-03", Config, Low, "No readiness probe on a Service backend",
		"Without a readiness probe the Service sends traffic to pods before they can serve it.", []string{"workloads", "services"}},
	{"CFG-04", Config, Low, "Mutable image tag",
		"latest or no tag means a restart can silently run a different image than the one tested.", []string{"workloads"}},
	{"CFG-05", Config, Low, "Namespace has no ResourceQuota",
		"Without a quota one team's workloads can consume the whole cluster.", []string{"resourcequotas", "pods"}},
	{"CFG-06", Config, Medium, "ResourceQuota nearly exhausted",
		"At 100% of a quota new pods and objects in the namespace are rejected.", []string{"resourcequotas"}},
	{"CFG-07", Config, Low, "Namespace does not enforce a Pod Security Standard",
		"Without the pod-security.kubernetes.io/enforce label, Pod Security Admission allows privileged pods.", []string{"namespaces"}},
}

func checkByID(id string) check {
	for _, c := range checks {
		if c.ID == id {
			return c
		}
	}
	panic("assess: unknown check " + id)
}
