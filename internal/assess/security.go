package assess

import (
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
)

var dangerousCaps = map[string]bool{
	"ALL": true, "SYS_ADMIN": true, "NET_ADMIN": true, "SYS_PTRACE": true, "SYS_MODULE": true,
	"DAC_READ_SEARCH": true, "SYS_RAWIO": true, "BPF": true, "PERFMON": true, "SYS_BOOT": true,
}

var sensitivePaths = []string{"/", "/etc", "/root", "/proc", "/sys", "/var/run/docker.sock", "/run/docker.sock",
	"/var/run/containerd", "/run/containerd", "/var/run/crio", "/var/lib/kubelet", "/var/lib/docker", "/var/log", "/home"}

type ctr struct {
	c    *corev1.Container
	kind string // container or initContainer
}

func containers(s *corev1.PodSpec) []ctr {
	var out []ctr
	for i := range s.InitContainers {
		out = append(out, ctr{&s.InitContainers[i], "initContainers"})
	}
	for i := range s.Containers {
		out = append(out, ctr{&s.Containers[i], "containers"})
	}
	return out
}

func (c ctr) path(field string) string {
	return fmt.Sprintf("spec.%s[%s].%s", c.kind, c.c.Name, field)
}

func (a *run) security() {
	admins := a.adminServiceAccounts()
	for _, w := range a.workloads {
		if a.skipNS(w.Namespace) {
			continue
		}
		s := w.spec
		psc := s.SecurityContext
		if psc == nil {
			psc = &corev1.PodSecurityContext{}
		}
		res := w.Resource
		cmd := ""

		var priv, caps, root, notEnforced, hardening []string
		for _, c := range containers(s) {
			sc := c.c.SecurityContext
			if sc == nil {
				sc = &corev1.SecurityContext{}
			}
			if sc.Privileged != nil && *sc.Privileged {
				priv = append(priv, c.path("securityContext.privileged: true"))
			}
			if sc.Capabilities != nil {
				for _, cp := range sc.Capabilities.Add {
					n := strings.TrimPrefix(strings.ToUpper(string(cp)), "CAP_")
					if dangerousCaps[n] {
						caps = append(caps, c.path("securityContext.capabilities.add: "+n))
					}
				}
			}
			user, userAt := psc.RunAsUser, "spec.securityContext.runAsUser"
			if sc.RunAsUser != nil {
				user, userAt = sc.RunAsUser, c.path("securityContext.runAsUser")
			}
			nonRoot := psc.RunAsNonRoot
			if sc.RunAsNonRoot != nil {
				nonRoot = sc.RunAsNonRoot
			}
			switch {
			case user != nil && *user == 0:
				root = append(root, userAt+": 0")
			case (nonRoot == nil || !*nonRoot) && (user == nil || *user == 0):
				notEnforced = append(notEnforced, c.c.Name)
			}
			var miss []string
			if sc.AllowPrivilegeEscalation == nil || *sc.AllowPrivilegeEscalation {
				miss = append(miss, "allowPrivilegeEscalation: false")
			}
			dropAll := false
			if sc.Capabilities != nil {
				for _, d := range sc.Capabilities.Drop {
					if strings.EqualFold(string(d), "ALL") {
						dropAll = true
					}
				}
			}
			if !dropAll {
				miss = append(miss, "capabilities.drop: [ALL]")
			}
			if sc.ReadOnlyRootFilesystem == nil || !*sc.ReadOnlyRootFilesystem {
				miss = append(miss, "readOnlyRootFilesystem: true")
			}
			sp := psc.SeccompProfile
			if sc.SeccompProfile != nil {
				sp = sc.SeccompProfile
			}
			if sp == nil {
				miss = append(miss, "seccompProfile: RuntimeDefault")
			} else if sp.Type == corev1.SeccompProfileTypeUnconfined {
				miss = append(miss, "seccompProfile is Unconfined (use RuntimeDefault)")
			}
			if len(miss) > 0 && (sc.Privileged == nil || !*sc.Privileged) {
				hardening = append(hardening, fmt.Sprintf("%s %s: missing %s", strings.TrimSuffix(c.kind, "s"), c.c.Name, strings.Join(miss, ", ")))
			}
		}
		if len(priv) > 0 {
			a.add("SEC-01", "", res, fmt.Sprintf("%s privileged, with full access to the node's devices and kernel.", plural(len(priv), "container runs", "containers run")),
				priv, "Remove privileged: true; grant only the specific capability the container needs.", cmd)
		}
		var host []string
		if s.HostNetwork {
			host = append(host, "spec.hostNetwork: true")
		}
		if s.HostPID {
			host = append(host, "spec.hostPID: true")
		}
		if s.HostIPC {
			host = append(host, "spec.hostIPC: true")
		}
		if len(host) > 0 {
			a.add("SEC-02", "", res, "The pod shares the node's "+hostWords(s)+", so it can reach node-local services and see other workloads.",
				host, "Remove the host namespace settings unless this is a node agent that needs them.", cmd)
		}
		var hp []string
		sev := Medium
		for _, v := range s.Volumes {
			if v.HostPath == nil {
				continue
			}
			p := strings.TrimRight(v.HostPath.Path, "/")
			if p == "" {
				p = "/"
			}
			hp = append(hp, fmt.Sprintf("spec.volumes[%s].hostPath.path: %s", v.Name, v.HostPath.Path))
			for _, sp := range sensitivePaths {
				if p == sp {
					sev = High
				}
			}
		}
		if len(hp) > 0 {
			msg := "The pod mounts the node's filesystem."
			if sev == High {
				msg = "The pod mounts a sensitive part of the node's filesystem (root, system directories or the container runtime socket), which allows taking over the node."
			}
			a.add("SEC-03", sev, res, msg, hp, "Use a PersistentVolume, ConfigMap or emptyDir instead; if a node agent needs it, mount it read-only and as narrowly as possible.", cmd)
		}
		if len(caps) > 0 {
			a.add("SEC-04", "", res, "Containers add Linux capabilities that give node-level powers.", caps,
				"Drop ALL capabilities and add back only narrow ones (for example NET_BIND_SERVICE).", cmd)
		}
		if len(root) > 0 {
			a.add("SEC-05", "", res, "The container process is configured to run as root.", root,
				"Set runAsUser to a non-zero UID and runAsNonRoot: true (build the image with a non-root USER).", cmd)
		} else if len(notEnforced) > 0 {
			a.add("SEC-06", "", res, fmt.Sprintf("Nothing stops %s from running as root: neither runAsNonRoot: true nor a non-zero runAsUser is set.", strings.Join(notEnforced, ", ")),
				[]string{"spec.securityContext.runAsNonRoot: not set", "containers' securityContext.runAsNonRoot / runAsUser: not set (" + strings.Join(notEnforced, ", ") + ")"},
				"Set securityContext.runAsNonRoot: true and a non-zero runAsUser.", cmd)
		}
		if len(hardening) > 0 {
			a.add("SEC-07", "", res, "Containers lack parts of the Restricted Pod Security baseline.", limit(hardening, 6),
				"Add a securityContext with allowPrivilegeEscalation: false, capabilities.drop: [ALL], readOnlyRootFilesystem: true and seccompProfile.type: RuntimeDefault.", cmd)
		}
		sa := s.ServiceAccountName
		if sa == "" {
			sa = "default"
		}
		if why, ok := admins[key(w.Namespace, sa)]; ok && (s.AutomountServiceAccountToken == nil || *s.AutomountServiceAccountToken) {
			a.add("SEC-08", "", res, fmt.Sprintf("It runs as ServiceAccount %s, which has %s, and the token is mounted into every container.", sa, why),
				[]string{"spec.serviceAccountName: " + sa, "automountServiceAccountToken: not false", why},
				"Give the ServiceAccount a Role with only the permissions it needs, and set automountServiceAccountToken: false if it does not call the API.", "")
		}
	}
}

func hostWords(s *corev1.PodSpec) string {
	var w []string
	if s.HostNetwork {
		w = append(w, "network")
	}
	if s.HostPID {
		w = append(w, "process namespace")
	}
	if s.HostIPC {
		w = append(w, "IPC namespace")
	}
	if len(w) > 1 {
		return strings.Join(w[:len(w)-1], ", ") + " and " + w[len(w)-1]
	}
	return strings.Join(w, "")
}

// adminServiceAccounts maps namespace/name of ServiceAccounts bound
// cluster-wide to cluster-admin or a wildcard ClusterRole to why.
func (a *run) adminServiceAccounts() map[string]string {
	out := map[string]string{}
	roles := a.clusterRoleIndex()
	for _, b := range a.s.clusterBindings {
		if b.RoleRef.Kind != "ClusterRole" {
			continue
		}
		why := ""
		if b.RoleRef.Name == "cluster-admin" {
			why = "cluster-admin through ClusterRoleBinding " + b.Name
		} else if r, ok := roles[b.RoleRef.Name]; ok && wildcard(r.Rules) {
			why = "wildcard access (ClusterRole " + r.Name + ") through ClusterRoleBinding " + b.Name
		}
		if why == "" {
			continue
		}
		for _, s := range b.Subjects {
			if s.Kind == "ServiceAccount" {
				out[key(s.Namespace, s.Name)] = why
			}
		}
	}
	return out
}
