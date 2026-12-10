package assess

import (
	"fmt"
	"strings"

	rbacv1 "k8s.io/api/rbac/v1"
)

// Roles and bindings managed by Kubernetes or the cloud provider.
var platformPrefixes = []string{"system:", "eks:", "eks-", "aks-", "aks:", "gce:", "gke-", "kubeadm:", "cloud-provider", "vpc-resource-controller"}

func platformRBAC(name string, lbls map[string]string) bool {
	if lbls["kubernetes.io/bootstrapping"] == "rbac-defaults" || lbls["addonmanager.kubernetes.io/mode"] != "" || lbls["eks.amazonaws.com/component"] != "" {
		return true
	}
	for _, p := range platformPrefixes {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

func (a *run) clusterRoleIndex() map[string]*rbacv1.ClusterRole {
	m := map[string]*rbacv1.ClusterRole{}
	for i := range a.s.clusterRoles {
		m[a.s.clusterRoles[i].Name] = &a.s.clusterRoles[i]
	}
	return m
}

func has(l []string, vals ...string) bool {
	for _, x := range l {
		for _, v := range vals {
			if x == v {
				return true
			}
		}
	}
	return false
}

func wildcard(rules []rbacv1.PolicyRule) bool {
	for _, r := range rules {
		if has(r.Verbs, "*") && has(r.Resources, "*") && (len(r.APIGroups) == 0 || has(r.APIGroups, "*")) {
			return true
		}
	}
	return false
}

func readsSecrets(rules []rbacv1.PolicyRule) bool {
	for _, r := range rules {
		if has(r.Resources, "secrets", "*") && has(r.Verbs, "get", "list", "watch", "*") && has(r.APIGroups, "", "*") && len(r.ResourceNames) == 0 {
			return true
		}
	}
	return false
}

func escalates(rules []rbacv1.PolicyRule) []string {
	var out []string
	for _, r := range rules {
		for _, v := range []string{"escalate", "bind", "impersonate"} {
			if has(r.Verbs, v) && !has(out, v) {
				out = append(out, v)
			}
		}
	}
	return out
}

func ruleText(rules []rbacv1.PolicyRule, match func(rbacv1.PolicyRule) bool) []string {
	var out []string
	for _, r := range rules {
		if match(r) {
			out = append(out, fmt.Sprintf("rule: apiGroups=[%s] resources=[%s] verbs=[%s]", strings.Join(quoteEmpty(r.APIGroups), ","), strings.Join(r.Resources, ","), strings.Join(r.Verbs, ",")))
		}
	}
	return limit(out, 4)
}

func quoteEmpty(l []string) []string {
	out := make([]string, len(l))
	for i, s := range l {
		if s == "" {
			s = `""`
		}
		out[i] = s
	}
	return out
}

var everyone = map[string]bool{"system:anonymous": true, "system:unauthenticated": true, "system:authenticated": true}

// subjects returns the binding's subjects Kurix should judge, and the
// "everyone" groups among them.
func (a *run) subjects(l []rbacv1.Subject) (judged, all []string) {
	for _, s := range l {
		if everyone[s.Name] {
			all = append(all, s.Kind+" "+s.Name)
			continue
		}
		if strings.HasPrefix(s.Name, "system:") || strings.HasPrefix(s.Name, "eks:") {
			continue
		}
		if s.Kind == "ServiceAccount" {
			if a.skipNS(s.Namespace) {
				continue
			}
			judged = append(judged, "ServiceAccount "+s.Namespace+"/"+s.Name)
			continue
		}
		judged = append(judged, s.Kind+" "+s.Name)
	}
	return
}

func (a *run) rbac() {
	croles := a.clusterRoleIndex()
	roles := map[string]*rbacv1.Role{}
	for i := range a.s.roles {
		r := &a.s.roles[i]
		roles[key(r.Namespace, r.Name)] = r
	}

	for _, b := range a.s.clusterBindings {
		judged, all := a.subjects(b.Subjects)
		res := Resource{Kind: "ClusterRoleBinding", Name: b.Name}
		ref := "ClusterRole " + b.RoleRef.Name
		if len(all) > 0 && !platformRBAC(b.Name, b.Labels) {
			a.add("RBAC-05", "", res, fmt.Sprintf("%s is granted cluster-wide to %s.", ref, strings.Join(all, ", ")),
				[]string{"roleRef: " + ref, "subjects: " + strings.Join(all, ", ")}, "Bind the role to named users, groups or ServiceAccounts instead.",
				"kubectl get clusterrolebinding "+b.Name+" -o yaml")
		}
		if len(judged) == 0 || platformRBAC(b.Name, b.Labels) {
			continue
		}
		ev := []string{"roleRef: " + ref, "subjects: " + strings.Join(limit(judged, 6), ", ")}
		cmd := "kubectl get clusterrolebinding " + b.Name + " -o yaml"
		if b.RoleRef.Name == "cluster-admin" {
			a.add("RBAC-01", "", res, fmt.Sprintf("cluster-admin is granted to %s.", strings.Join(limit(judged, 4), ", ")), ev,
				"Replace it with a role scoped to what the subject needs; keep cluster-admin for break-glass access.", cmd)
			continue
		}
		r := croles[b.RoleRef.Name]
		if r == nil || b.RoleRef.Kind != "ClusterRole" {
			continue
		}
		if wildcard(r.Rules) {
			a.add("RBAC-02", "", res, fmt.Sprintf("%s grants every verb on every resource, cluster-wide, to %s.", ref, strings.Join(limit(judged, 4), ", ")),
				append(ev, ruleText(r.Rules, func(p rbacv1.PolicyRule) bool { return has(p.Verbs, "*") && has(p.Resources, "*") })...),
				"List the specific resources and verbs the subject needs.", cmd)
			continue
		}
		if esc := escalates(r.Rules); len(esc) > 0 {
			a.add("RBAC-04", "", res, fmt.Sprintf("%s allows %s cluster-wide, so %s can grant itself any permission.", ref, strings.Join(esc, ", "), strings.Join(limit(judged, 4), ", ")),
				append(ev, ruleText(r.Rules, func(p rbacv1.PolicyRule) bool { return has(p.Verbs, "escalate", "bind", "impersonate") })...),
				"Remove escalate, bind and impersonate unless the subject manages RBAC.", cmd)
		}
		if readsSecrets(r.Rules) && !has([]string{"admin", "edit", "view"}, r.Name) {
			a.add("RBAC-03", "", res, fmt.Sprintf("%s lets %s read Secrets in every namespace.", ref, strings.Join(limit(judged, 4), ", ")),
				append(ev, ruleText(r.Rules, func(p rbacv1.PolicyRule) bool { return has(p.Resources, "secrets", "*") })...),
				"Use a RoleBinding in the namespaces it needs, or restrict resourceNames.", cmd)
		}
	}

	for _, b := range a.s.roleBindings {
		if a.skipNS(b.Namespace) {
			continue
		}
		judged, all := a.subjects(b.Subjects)
		res := Resource{Kind: "RoleBinding", Namespace: b.Namespace, Name: b.Name}
		ref := b.RoleRef.Kind + " " + b.RoleRef.Name
		cmd := fmt.Sprintf("kubectl get rolebinding -n %s %s -o yaml", b.Namespace, b.Name)
		if len(all) > 0 && !platformRBAC(b.Name, b.Labels) {
			a.add("RBAC-05", "", res, fmt.Sprintf("%s is granted in %s to %s.", ref, b.Namespace, strings.Join(all, ", ")),
				[]string{"roleRef: " + ref, "subjects: " + strings.Join(all, ", ")}, "Bind the role to named users, groups or ServiceAccounts instead.", cmd)
		}
		if len(judged) == 0 || platformRBAC(b.Name, b.Labels) {
			continue
		}
		var rules []rbacv1.PolicyRule
		switch b.RoleRef.Kind {
		case "Role":
			if r := roles[key(b.Namespace, b.RoleRef.Name)]; r != nil && !platformRBAC(r.Name, r.Labels) {
				rules = r.Rules
			}
		case "ClusterRole":
			if b.RoleRef.Name == "cluster-admin" {
				rules = []rbacv1.PolicyRule{{APIGroups: []string{"*"}, Resources: []string{"*"}, Verbs: []string{"*"}}}
			} else if r := croles[b.RoleRef.Name]; r != nil && !platformRBAC(r.Name, r.Labels) && !has([]string{"admin", "edit", "view"}, r.Name) {
				rules = r.Rules
			}
		}
		ev := []string{"roleRef: " + ref, "subjects: " + strings.Join(limit(judged, 6), ", ")}
		if wildcard(rules) {
			a.add("RBAC-02", Medium, res, fmt.Sprintf("%s grants every verb on every resource in %s to %s.", ref, b.Namespace, strings.Join(limit(judged, 4), ", ")),
				append(ev, ruleText(rules, func(p rbacv1.PolicyRule) bool { return has(p.Verbs, "*") && has(p.Resources, "*") })...),
				"List the specific resources and verbs the subject needs (or use the built-in admin/edit roles).", cmd)
		} else if esc := escalates(rules); len(esc) > 0 {
			a.add("RBAC-04", Medium, res, fmt.Sprintf("%s allows %s in %s.", ref, strings.Join(esc, ", "), b.Namespace),
				append(ev, ruleText(rules, func(p rbacv1.PolicyRule) bool { return has(p.Verbs, "escalate", "bind", "impersonate") })...),
				"Remove escalate, bind and impersonate unless the subject manages RBAC.", cmd)
		}
	}
}
