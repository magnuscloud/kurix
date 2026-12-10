package rca

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/magnuscloud/kurix/internal/inspect"
)

// facts is the evidence flattened for the rules.
type facts struct {
	rep *Report
	w   *workload
	// logs are every extracted error line, newest run first.
	logs []logFact
	// containers are the troubled containers of the collected pods.
	containers []containerFact
	used       map[string]bool // citations already explained by a cause
}

type logFact struct {
	pod, container string
	previous       bool
	line           LogLine
}

func (l logFact) citation() Citation {
	src, run := "log", "current run"
	if l.previous {
		src, run = "previous-log", "previous run"
	}
	ref := fmt.Sprintf("pod %s / %s (%s), line %d", l.pod, l.container, run, l.line.N)
	text := l.line.Text
	if l.line.Repeat > 0 {
		text += fmt.Sprintf("  (repeated %d more times)", l.line.Repeat)
	}
	return Citation{Source: src, Ref: ref, Text: text}
}

type containerFact struct {
	pod inspect.PodInfo
	c   inspect.ContainerInfo
}

func (f containerFact) citation() Citation {
	c := f.c
	parts := []string{"state " + firstNonEmpty(c.State, "unknown")}
	if c.Reason != "" {
		parts[0] += " (" + c.Reason + ")"
	}
	if c.LastReason != "" {
		parts = append(parts, "last termination "+c.LastReason)
	}
	if c.ExitCode != nil {
		parts = append(parts, fmt.Sprintf("exit code %d", *c.ExitCode))
	}
	if c.RestartCount > 0 {
		parts = append(parts, fmt.Sprintf("%d restarts", c.RestartCount))
	}
	if c.MemoryLimit != "" {
		parts = append(parts, "memory limit "+c.MemoryLimit)
	}
	if c.Message != "" {
		parts = append(parts, c.Message)
	}
	return Citation{Source: "status", Ref: "pod " + f.pod.Name + " / " + c.Name, Text: strings.Join(parts, ", ")}
}

func newFacts(rep *Report, w *workload) *facts {
	f := &facts{rep: rep, w: w, used: map[string]bool{}}
	for _, pe := range rep.Evidence.Pods {
		// Previous runs first: a crash-looping container's cause is in the
		// log of the run that died.
		logs := append([]ContainerLog{}, pe.Logs...)
		sort.SliceStable(logs, func(i, j int) bool { return logs[i].Previous && !logs[j].Previous })
		for _, l := range logs {
			for i := len(l.ErrorLines) - 1; i >= 0; i-- {
				f.logs = append(f.logs, logFact{pod: pe.Pod.Name, container: l.Container, previous: l.Previous, line: l.ErrorLines[i]})
			}
		}
		if pe.Pod.Status == inspect.StatusHealthy {
			continue
		}
		for _, c := range pe.Pod.Containers {
			if !c.Ready || c.RestartCount > 0 || c.State == "Waiting" || (c.State == "Terminated" && c.Reason != "Completed") {
				f.containers = append(f.containers, containerFact{pod: pe.Pod, c: c})
			}
		}
	}
	return f
}

// logsMatching returns citations for error lines that match re, at most n.
func (f *facts) logsMatching(re *regexp.Regexp, n int) ([]logFact, []Citation) {
	var lf []logFact
	var cits []Citation
	seen := map[string]bool{}
	for _, l := range f.logs {
		if !re.MatchString(l.line.Text) || seen[l.line.Text] {
			continue
		}
		seen[l.line.Text] = true
		lf = append(lf, l)
		cits = append(cits, l.citation())
		if len(cits) == n {
			break
		}
	}
	return lf, cits
}

// eventsMatching returns Warning events whose reason or message match.
func (f *facts) eventsMatching(reasons []string, msg *regexp.Regexp, n int) []inspect.EventInfo {
	var out []inspect.EventInfo
	for _, e := range f.rep.Evidence.Events {
		if len(reasons) > 0 && !contains(reasons, e.Reason) {
			continue
		}
		if msg != nil && !msg.MatchString(e.Message) {
			continue
		}
		out = append(out, e)
		if len(out) == n {
			break
		}
	}
	return out
}

func eventCitation(e inspect.EventInfo) Citation {
	text := e.Reason
	if e.Count > 1 {
		text += fmt.Sprintf(" (×%d)", e.Count)
	}
	return Citation{Source: "event", Ref: e.Object, Text: text + ": " + e.Message}
}

func eventCitations(evs []inspect.EventInfo) []Citation {
	var out []Citation
	for _, e := range evs {
		out = append(out, eventCitation(e))
	}
	return out
}

func (f *facts) rollout() *Rollout { return f.rep.Evidence.Rollout }

// revRef names the latest rollout step, "revision 3 → 4".
func (f *facts) revRef() string {
	r := f.rollout()
	if r == nil {
		return ""
	}
	if r.Previous == nil {
		return fmt.Sprintf("revision %d", r.Current.Number)
	}
	return fmt.Sprintf("revision %d → %d", r.Previous.Number, r.Current.Number)
}

func (f *facts) changes(field string) []Change {
	r := f.rollout()
	if r == nil {
		return nil
	}
	var out []Change
	for _, c := range r.Changes {
		if field == "" || c.Field == field {
			out = append(out, c)
		}
	}
	return out
}

func (f *facts) changeCitation(c Change) Citation {
	what := c.Field
	if c.Key != "" {
		what += " " + c.Key
	}
	if c.Container != "" {
		what += " (container " + c.Container + ")"
	}
	from, to := c.From, c.To
	if from == "" {
		from = "(unset)"
	}
	if to == "" {
		to = "(unset)"
	}
	return Citation{Source: "rollout", Ref: f.revRef(), Text: fmt.Sprintf("%s: %s → %s", what, from, to)}
}

// controller is the kubectl resource fixes act on, e.g. deployment/web.
func (f *facts) controller() string {
	return strings.ToLower(f.w.ctrlKind) + "/" + f.w.ctrlName
}

func (f *facts) ns() string { return f.w.namespace }

// rollbackFix suggests undoing the latest rollout, when there is one.
func (f *facts) rollbackFix() *Fix {
	r := f.rollout()
	if r == nil || r.Previous == nil || f.w.ctrlKind == "CronJob" || f.w.ctrlKind == "Job" {
		return nil
	}
	return &Fix{
		Title:   fmt.Sprintf("Roll back to revision %d", r.Previous.Number),
		Detail:  "Restores the last pod template that was running before this change.",
		Command: fmt.Sprintf("kubectl rollout undo %s -n %s --to-revision=%d", f.controller(), f.ns(), r.Previous.Number),
	}
}

func withFix(fixes []Fix, extra *Fix) []Fix {
	if extra != nil {
		return append([]Fix{*extra}, fixes...)
	}
	return fixes
}

// rule tests one hypothesis.
type rule struct {
	what string // shown in Report.Checked
	run  func(f *facts) []Cause
}

var rules = []rule{
	{"image can be pulled (tag, registry credentials, network)", ruleImagePull},
	{"referenced ConfigMaps, Secrets and keys exist", ruleConfigRef},
	{"containers stay within their memory limits (OOMKilled)", ruleOOM},
	{"pods can be scheduled (resources, selectors, taints)", ruleUnschedulable},
	{"volume claims are bound", ruleClaims},
	{"pod creation is not blocked (quota, admission)", ruleFailedCreate},
	{"dependencies named in the logs are reachable (DNS, Service, endpoints, port)", ruleDependency},
	{"the application does not fail at startup (configuration, files, permissions)", ruleAppStartup},
	{"the container command exists and can run (exit codes 126, 127, 139)", ruleExitCode},
	{"nodes are ready and not evicting pods", ruleNode},
	{"liveness, readiness and startup probes pass", ruleProbes},
	{"the latest rollout is progressing", ruleRollout},
}

func runRules(rep *Report, w *workload) {
	f := newFacts(rep, w)
	for _, r := range rules {
		rep.Checked = append(rep.Checked, r.what)
		rep.Causes = append(rep.Causes, r.run(f)...)
	}
	sort.SliceStable(rep.Causes, func(i, j int) bool {
		return rep.Causes[i].Confidence.rank() > rep.Causes[j].Confidence.rank()
	})
}

// ---- image ------------------------------------------------------------------

var (
	pullReasons   = map[string]bool{"ErrImagePull": true, "ImagePullBackOff": true, "InvalidImageName": true}
	pullEventMsg  = regexp.MustCompile(`(?i)(pull|image)`)
	pullNotFound  = regexp.MustCompile(`(?i)(manifest unknown|not found|does not exist|no such manifest|name unknown|manifest for .* not found)`)
	pullAuth      = regexp.MustCompile(`(?i)(unauthorized|authentication required|access denied|pull access denied|denied|forbidden|\b401\b|\b403\b|no basic auth credentials)`)
	pullNetwork   = regexp.MustCompile(`(?i)(i/o timeout|no such host|connection refused|x509|tls|context deadline exceeded|dial tcp|network is unreachable)`)
	pullRateLimit = regexp.MustCompile(`(?i)(toomanyrequests|rate limit)`)
)

func ruleImagePull(f *facts) []Cause {
	var out []Cause
	for _, cf := range f.containers {
		if !pullReasons[cf.c.Reason] {
			continue
		}
		key := "image/" + cf.c.Name
		if f.used[key] {
			continue
		}
		f.used[key] = true
		evs := f.eventsMatching([]string{"Failed", "BackOff", "ErrImagePull", "InspectFailed"}, pullEventMsg, 3)
		cits := append([]Citation{cf.citation()}, eventCitations(evs)...)
		msg := cf.c.Message
		for _, e := range evs {
			msg += " " + e.Message
		}
		image := cf.c.Image
		for _, ch := range f.changes("image") {
			if ch.Container == cf.c.Name && ch.To == image {
				out = append(out, Cause{
					ID: "image.changed", Category: "Image", Confidence: High,
					Title:       fmt.Sprintf("Image %s introduced by the latest rollout cannot be pulled", image),
					Explanation: fmt.Sprintf("The kubelet cannot pull %s, and %s changed the image from %s. The previous image was running.", image, f.revRef(), ch.From),
					Citations:   append(cits, f.changeCitation(ch)),
					Fixes: withFix([]Fix{{
						Title:   "Set the image back, or to a tag that exists",
						Command: fmt.Sprintf("kubectl set image %s -n %s %s=%s", f.controller(), f.ns(), cf.c.Name, ch.From),
					}}, f.rollbackFix()),
				})
				return out
			}
		}
		c := Cause{Category: "Image", Citations: cits}
		switch {
		case cf.c.Reason == "InvalidImageName":
			c.ID, c.Confidence, c.Title = "image.invalid", High, fmt.Sprintf("Image reference %q is not valid", image)
			c.Explanation = "The kubelet rejected the image name itself, before contacting any registry."
			c.Fixes = []Fix{{Title: "Correct the image reference (registry/repository:tag)", Command: fmt.Sprintf("kubectl set image %s -n %s %s=<registry>/<repository>:<tag>", f.controller(), f.ns(), cf.c.Name)}}
		case pullNotFound.MatchString(msg):
			c.ID, c.Confidence, c.Title = "image.not-found", High, fmt.Sprintf("Image %s does not exist in the registry", image)
			c.Explanation = "The registry answered that this repository or tag does not exist. A mistyped or unpublished tag is the usual cause."
			c.Fixes = []Fix{{Title: "Use a tag that exists", Detail: "List the repository's tags in the registry and pick a published one.", Command: fmt.Sprintf("kubectl set image %s -n %s %s=<image>:<existing-tag>", f.controller(), f.ns(), cf.c.Name)}}
		case pullAuth.MatchString(msg):
			c.ID, c.Confidence, c.Title = "image.auth", High, fmt.Sprintf("The registry refuses to serve %s without valid credentials", image)
			c.Explanation = "The registry answered with an authorization error. The pod's imagePullSecrets, or the node's registry role, do not grant access."
			c.Fixes = []Fix{
				{Title: "Add or fix an imagePullSecret for the registry", Command: fmt.Sprintf("kubectl create secret docker-registry regcred -n %s --docker-server=<registry> --docker-username=<user> --docker-password=<token>", f.ns())},
				{Title: "On EKS/AKS, check the node role can pull from ECR/ACR"},
			}
		case pullRateLimit.MatchString(msg):
			c.ID, c.Confidence, c.Title = "image.rate-limited", High, "The registry is rate-limiting image pulls"
			c.Explanation = "The registry answered 'too many requests'."
			c.Fixes = []Fix{{Title: "Authenticate pulls or mirror the image to a private registry"}}
		case pullNetwork.MatchString(msg):
			c.ID, c.Confidence, c.Title = "image.network", Medium, "Nodes cannot reach the image registry"
			c.Explanation = "Pulling failed with a network error (DNS, timeout or TLS) rather than an answer from the registry."
			c.Fixes = []Fix{{Title: "Check the nodes' egress to the registry (NAT, proxy, firewall, VPC endpoints)"}}
		default:
			c.ID, c.Confidence, c.Title = "image.pull", Medium, fmt.Sprintf("Image %s cannot be pulled", image)
			c.Explanation = "The kubelet reports a pull failure; the events do not say why."
			c.Fixes = []Fix{{Title: "Check that the image exists and the node may pull it", Command: "docker pull " + image}}
		}
		out = append(out, c)
	}
	return out
}

// ---- configuration references -------------------------------------------------

var (
	missingObject = regexp.MustCompile(`(?i)(secret|configmap)s? "?([a-z0-9.-]+)"? not found`)
	missingKey    = regexp.MustCompile(`(?i)couldn't find key (\S+) in (Secret|ConfigMap) ([a-z0-9.-]+)/([a-z0-9.-]+)`)
)

func ruleConfigRef(f *facts) []Cause {
	var out []Cause
	// What the kubelet says.
	var cits []Citation
	var says []string
	for _, cf := range f.containers {
		if cf.c.Reason == "CreateContainerConfigError" || cf.c.Reason == "CreateContainerError" {
			if missingObject.MatchString(cf.c.Message) || missingKey.MatchString(cf.c.Message) {
				cits = append(cits, cf.citation())
				says = append(says, cf.c.Message)
			}
		}
	}
	for _, e := range f.eventsMatching([]string{"Failed", "FailedMount"}, regexp.MustCompile(`(?i)not found|couldn't find key`), 3) {
		cits = append(cits, eventCitation(e))
		says = append(says, e.Message)
	}
	// What Kurix found itself.
	rel := f.rep.Evidence.Related
	var missing []string
	for _, cm := range rel.ConfigMaps {
		if !cm.Exists {
			missing = append(missing, "ConfigMap "+cm.Name)
			cits = append(cits, Citation{Source: "related", Ref: "ConfigMap " + f.ns() + "/" + cm.Name, Text: "referenced by the pod template but does not exist"})
		} else if len(cm.Missing) > 0 {
			missing = append(missing, fmt.Sprintf("key %s in ConfigMap %s", strings.Join(cm.Missing, ", "), cm.Name))
			cits = append(cits, Citation{Source: "related", Ref: "ConfigMap " + f.ns() + "/" + cm.Name, Text: "has keys " + strings.Join(cm.Keys, ", ") + "; missing " + strings.Join(cm.Missing, ", ")})
		}
	}
	for _, s := range rel.Secrets {
		if !s.Exists {
			missing = append(missing, "Secret "+s.Name)
			cits = append(cits, Citation{Source: "related", Ref: "Secret " + f.ns() + "/" + s.Name, Text: "referenced by the pod template but does not exist"})
		} else if len(s.Missing) > 0 {
			missing = append(missing, fmt.Sprintf("key %s in Secret %s", strings.Join(s.Missing, ", "), s.Name))
			cits = append(cits, Citation{Source: "related", Ref: "Secret " + f.ns() + "/" + s.Name, Text: "has keys " + strings.Join(s.Keys, ", ") + " (values not read); missing " + strings.Join(s.Missing, ", ")})
		}
	}
	if len(says) == 0 && len(missing) == 0 {
		return nil
	}
	// Only a cause when it hurts: a container cannot start, or the
	// kubelet says so.
	if len(says) == 0 && !f.anyWaiting("CreateContainerConfigError", "ContainerCreating", "CreateContainerError") {
		return nil
	}
	what := strings.Join(missing, "; ")
	if what == "" {
		what = says[0]
	}
	c := Cause{
		ID: "config.missing-reference", Category: "Configuration", Confidence: High,
		Title:       "Missing " + what,
		Explanation: "The pod template references configuration that does not exist, so the kubelet cannot create the container.",
		Citations:   cits,
	}
	for _, s := range rel.Secrets {
		if !s.Exists || len(s.Missing) > 0 {
			key := "<key>"
			if len(s.Missing) > 0 {
				key = s.Missing[0]
			}
			c.Fixes = append(c.Fixes, Fix{Title: "Create the Secret or add the missing key", Detail: "Kurix never reads or writes Secret values; supply the value yourself.",
				Command: fmt.Sprintf("kubectl create secret generic %s -n %s --from-literal=%s=<value>  # or edit the existing Secret", s.Name, f.ns(), key)})
		}
	}
	for _, cm := range rel.ConfigMaps {
		if !cm.Exists || len(cm.Missing) > 0 {
			key := "<key>"
			if len(cm.Missing) > 0 {
				key = cm.Missing[0]
			}
			c.Fixes = append(c.Fixes, Fix{Title: "Create the ConfigMap or add the missing key",
				Command: fmt.Sprintf("kubectl create configmap %s -n %s --from-literal=%s=<value>  # or edit the existing ConfigMap", cm.Name, f.ns(), key)})
		}
	}
	// Did the latest rollout add the broken reference?
	var refs, objects []string
	for _, cm := range rel.ConfigMaps {
		for _, k := range cm.Missing {
			refs = append(refs, "from ConfigMap "+cm.Name+" key "+k)
		}
		if !cm.Exists {
			objects = append(objects, cm.Name)
		}
	}
	for _, sr := range rel.Secrets {
		for _, k := range sr.Missing {
			refs = append(refs, "from Secret "+sr.Name+" key "+k)
		}
		if !sr.Exists {
			objects = append(objects, sr.Name)
		}
	}
	for _, ch := range f.changes("") {
		added := ch.Field == "env" && contains(refs, ch.To) && ch.From != ch.To
		for _, n := range objects {
			if (ch.Field == "env" || ch.Field == "envFrom" || ch.Field == "volumes") && strings.Contains(ch.To+" ", " "+n+" ") && !strings.Contains(ch.From+" ", " "+n+" ") {
				added = true
			}
		}
		if added {
			c.Citations = append(c.Citations, f.changeCitation(ch))
			c.Explanation += " The reference was changed by " + f.revRef() + "; the previous one worked."
			c.Fixes = withFix(c.Fixes, f.rollbackFix())
			break
		}
	}
	if len(c.Fixes) == 0 {
		c.Fixes = []Fix{{Title: "Create the missing object or fix the reference in the pod template"}}
	}
	return append(out, c)
}

func (f *facts) anyWaiting(reasons ...string) bool {
	for _, cf := range f.containers {
		if cf.c.State == "Waiting" && contains(reasons, cf.c.Reason) {
			return true
		}
	}
	return false
}

// ---- memory -------------------------------------------------------------------

var oomLog = regexp.MustCompile(`(?i)(out ?of ?memory|outofmemoryerror|heap space|cannot allocate memory|memory limit|oom)`)

func ruleOOM(f *facts) []Cause {
	var out []Cause
	for _, cf := range f.containers {
		if cf.c.Reason != "OOMKilled" && cf.c.LastReason != "OOMKilled" {
			continue
		}
		key := "oom/" + cf.c.Name
		if f.used[key] {
			continue
		}
		f.used[key] = true
		cits := []Citation{cf.citation()}
		_, lc := f.logsMatching(oomLog, 2)
		cits = append(cits, lc...)
		limit := cf.c.MemoryLimit
		if limit == "" {
			out = append(out, Cause{
				ID: "memory.node-oom", Category: "Resources", Confidence: High,
				Title:       fmt.Sprintf("Container %s is killed for using too much memory, and has no memory limit", cf.c.Name),
				Explanation: "The container was OOMKilled without a memory limit of its own, so the node ran out of memory.",
				Citations:   cits,
				Fixes: []Fix{{Title: "Set a memory request and limit that match the app's real usage",
					Command: fmt.Sprintf("kubectl set resources %s -n %s -c %s --requests=memory=<n>Mi --limits=memory=<n>Mi", f.controller(), f.ns(), cf.c.Name)}},
			})
			continue
		}
		for _, ch := range f.changes("resources") {
			if ch.Container != cf.c.Name || ch.Key != "limits.memory" {
				continue
			}
			from, e1 := resource.ParseQuantity(ch.From)
			to, e2 := resource.ParseQuantity(ch.To)
			if e1 == nil && e2 == nil && to.Cmp(from) < 0 {
				out = append(out, Cause{
					ID: "memory.limit-lowered", Category: "Resources", Confidence: High,
					Title:       fmt.Sprintf("Memory limit of %s lowered from %s to %s by the latest rollout", cf.c.Name, ch.From, ch.To),
					Explanation: fmt.Sprintf("The container is OOMKilled at %s. %s lowered its memory limit from %s, at which it was running.", ch.To, f.revRef(), ch.From),
					Citations:   append(cits, f.changeCitation(ch)),
					Fixes: withFix([]Fix{{Title: "Restore the memory limit",
						Command: fmt.Sprintf("kubectl set resources %s -n %s -c %s --limits=memory=%s", f.controller(), f.ns(), cf.c.Name, ch.From)}}, f.rollbackFix()),
				})
				goto next
			}
		}
		{
			suggest := limit
			if q, err := resource.ParseQuantity(limit); err == nil {
				q2 := resource.NewQuantity(q.Value()*2, resource.BinarySI)
				suggest = q2.String()
			}
			out = append(out, Cause{
				ID: "memory.limit-exceeded", Category: "Resources", Confidence: High,
				Title:       fmt.Sprintf("Container %s exceeds its %s memory limit (OOMKilled)", cf.c.Name, limit),
				Explanation: "The kernel killed the container because it used more memory than its limit. Either the limit is too low for the workload or the app leaks memory.",
				Citations:   cits,
				Fixes: []Fix{
					{Title: "Raise the memory limit", Detail: "Size it from observed usage (kubectl top pod, Prometheus container_memory_working_set_bytes).",
						Command: fmt.Sprintf("kubectl set resources %s -n %s -c %s --limits=memory=%s", f.controller(), f.ns(), cf.c.Name, suggest)},
					{Title: "If usage grows without bound, profile the app for a memory leak"},
				},
			})
		}
	next:
	}
	return out
}

// ---- scheduling -----------------------------------------------------------------

var (
	schedInsufficient = regexp.MustCompile(`Insufficient ([a-z0-9./-]*[a-z0-9])`)
	schedSelector     = regexp.MustCompile(`(?i)didn't match (Pod's )?node (affinity|selector)`)
	schedTaint        = regexp.MustCompile(`(?i)(untolerated taint|had taint|taint\(s\) that the pod didn't tolerate)`)
	schedVolume       = regexp.MustCompile(`(?i)(unbound immediate PersistentVolumeClaims|volume node affinity conflict|persistentvolumeclaim .* not found)`)
	schedTooMany      = regexp.MustCompile(`(?i)Too many pods`)
)

func ruleUnschedulable(f *facts) []Cause {
	var msgs []string
	var cits []Citation
	for _, pe := range f.rep.Evidence.Pods {
		if pe.Pod.Reason == "Unschedulable" && pe.Pod.Message != "" {
			msgs = append(msgs, pe.Pod.Message)
			cits = append(cits, Citation{Source: "status", Ref: "pod " + pe.Pod.Name, Text: "PodScheduled=False Unschedulable: " + pe.Pod.Message})
			break
		}
	}
	for _, e := range f.eventsMatching([]string{"FailedScheduling"}, nil, 2) {
		msgs = append(msgs, e.Message)
		cits = append(cits, eventCitation(e))
	}
	if len(msgs) == 0 {
		return nil
	}
	all := strings.Join(msgs, " ")
	c := Cause{Category: "Scheduling", Confidence: High, Citations: cits}
	req := f.requests()
	switch {
	case schedVolume.MatchString(all):
		return nil // ruleClaims explains it
	case schedInsufficient.MatchString(all):
		res := schedInsufficient.FindStringSubmatch(all)[1]
		c.ID = "scheduling.insufficient-" + strings.ReplaceAll(res, "/", "-")
		c.Title = fmt.Sprintf("No node has enough free %s for the pod's request", res)
		c.Explanation = "The scheduler found no node with enough unreserved " + res + " for the pod's requests"
		if req != "" {
			c.Explanation += " (" + req + ")"
			c.Citations = append(c.Citations, Citation{Source: "status", Ref: "pod template", Text: "requests: " + req})
		}
		c.Explanation += ". Requests are reserved, not used, capacity."
		changed := false
		for _, ch := range f.changes("resources") {
			if strings.HasPrefix(ch.Key, "requests.") {
				c.Citations = append(c.Citations, f.changeCitation(ch))
				changed = true
			}
		}
		if changed {
			c.Explanation += " " + f.revRef() + " changed the requests."
		}
		c.Fixes = []Fix{
			{Title: "Lower the request to what the app needs", Command: fmt.Sprintf("kubectl set resources %s -n %s --requests=%s=<smaller>", f.controller(), f.ns(), strings.TrimPrefix(res, "requests."))},
			{Title: "Or add capacity: a larger node size, more nodes, or let the cluster autoscaler scale the node group"},
		}
		if strings.Contains(all, "not ready") {
			c.Fixes = append(c.Fixes, Fix{Title: "Bring the NotReady nodes back; their capacity is unavailable"})
		}
	case schedSelector.MatchString(all):
		c.ID, c.Title = "scheduling.node-selector", "No node matches the pod's node selector or affinity"
		c.Explanation = "Every node was excluded by the pod's nodeSelector or node affinity rules."
		c.Fixes = []Fix{{Title: "Correct the nodeSelector/affinity, or label a node to match", Command: "kubectl get nodes --show-labels"}}
		for _, ch := range f.changes("nodeSelector") {
			c.Citations = append(c.Citations, f.changeCitation(ch))
			c.Fixes = withFix(c.Fixes, f.rollbackFix())
		}
	case schedTaint.MatchString(all):
		c.ID, c.Title = "scheduling.taint", "Nodes carry taints the pod does not tolerate"
		c.Explanation = "The scheduler skipped the nodes because of taints the pod has no toleration for."
		c.Fixes = []Fix{{Title: "Add a toleration for the taint, or schedule onto an untainted node group", Command: "kubectl describe nodes | grep -i taints"}}
	case schedTooMany.MatchString(all):
		c.ID, c.Title = "scheduling.pod-limit", "Nodes have reached their maximum pod count"
		c.Explanation = "Every node is at its pod limit (on EKS this follows from the instance's ENI/IP limits)."
		c.Fixes = []Fix{{Title: "Add nodes, or use larger instances / prefix delegation for more pods per node"}}
	default:
		c.ID, c.Confidence, c.Title = "scheduling.other", Medium, "The scheduler cannot place the pod"
		c.Explanation = "The scheduler reported a reason Kurix has no specific rule for; it is quoted below."
		c.Fixes = []Fix{{Title: "Read the scheduler's message and adjust the pod's constraints"}}
	}
	return []Cause{c}
}

func (f *facts) requests() string {
	var out []string
	for _, pe := range f.rep.Evidence.Pods {
		for _, r := range pe.Resources {
			if r.CPURequest != "" {
				out = append(out, r.Container+" cpu "+r.CPURequest)
			}
			if r.MemoryRequest != "" {
				out = append(out, r.Container+" memory "+r.MemoryRequest)
			}
		}
		if len(out) > 0 {
			break
		}
	}
	return strings.Join(out, ", ")
}

// ---- storage ----------------------------------------------------------------------

func ruleClaims(f *facts) []Cause {
	var out []Cause
	for _, cl := range f.rep.Evidence.Related.Claims {
		if cl.Phase == "Bound" {
			continue
		}
		cits := []Citation{{Source: "related", Ref: "PersistentVolumeClaim " + f.ns() + "/" + cl.Name, Text: "phase " + cl.Phase + storageClass(cl.StorageClass)}}
		for _, e := range f.rep.Evidence.Events {
			if e.Object == "PersistentVolumeClaim/"+cl.Name && e.Type == "Warning" {
				cits = append(cits, eventCitation(e))
			}
		}
		c := Cause{ID: "storage.claim-" + strings.ToLower(cl.Phase), Category: "Storage", Confidence: High, Citations: cits}
		switch cl.Phase {
		case "Missing":
			c.Title = "Volume claim " + cl.Name + " does not exist"
			c.Explanation = "The pod mounts a PersistentVolumeClaim that is not in the namespace, so it cannot start."
			c.Fixes = []Fix{{Title: "Create the claim or fix the volume's claimName"}}
		case "Lost":
			c.Title = "Volume claim " + cl.Name + " lost its PersistentVolume"
			c.Explanation = "The claim's PersistentVolume " + cl.Volume + " no longer exists."
			c.Fixes = []Fix{{Title: "Restore the volume from backup, or recreate the claim"}}
		default:
			c.Title = "Volume claim " + cl.Name + " is not bound"
			c.Explanation = "The pod waits for the claim to bind to a volume" + storageClass(cl.StorageClass) + "."
			c.Fixes = []Fix{
				{Title: "Check the storage class and its provisioner", Command: "kubectl get storageclass"},
				{Title: "On EKS, check the EBS CSI driver add-on and its IAM role; on AKS, the disk CSI driver"},
			}
		}
		out = append(out, c)
	}
	return out
}

func storageClass(sc string) string {
	if sc == "" {
		return ""
	}
	return " (storage class " + sc + ")"
}

// ---- pod creation -----------------------------------------------------------------

var (
	quotaMsg     = regexp.MustCompile(`(?i)exceeded quota|must specify limits|must specify requests|LimitRange`)
	admissionMsg = regexp.MustCompile(`(?i)(forbidden|admission webhook|violates PodSecurity|denied the request)`)
)

func ruleFailedCreate(f *facts) []Cause {
	evs := f.eventsMatching([]string{"FailedCreate"}, nil, 2)
	if len(evs) == 0 {
		return nil
	}
	c := Cause{Category: "Configuration", Confidence: High, Citations: eventCitations(evs)}
	switch m := evs[0].Message; {
	case quotaMsg.MatchString(m):
		c.ID, c.Title = "create.quota", "A ResourceQuota or LimitRange blocks new pods"
		c.Explanation = "The controller cannot create pods because the namespace's quota or limit rules reject them."
		c.Fixes = []Fix{{Title: "Raise the quota or set requests/limits that fit it", Command: "kubectl describe resourcequota,limitrange -n " + f.ns()}}
	case admissionMsg.MatchString(m):
		c.ID, c.Title = "create.admission", "An admission policy rejects the pods"
		c.Explanation = "Pod Security admission or a validating webhook refuses the pod spec."
		c.Fixes = []Fix{{Title: "Change the pod spec to satisfy the policy quoted below, or request an exception"}}
	default:
		c.ID, c.Confidence, c.Title = "create.failed", Medium, "The controller cannot create pods"
		c.Explanation = "The controller reports FailedCreate; its message is quoted below."
		c.Fixes = []Fix{{Title: "Resolve the error in the FailedCreate event"}}
	}
	return []Cause{c}
}

// ---- dependencies -----------------------------------------------------------------

var (
	dependencyError = regexp.MustCompile(`(?i)(connection refused|econnrefused|enotfound|bad address|could not resolve host|unknownhostexception|name does not resolve|no such host|could not translate host name|name or service not known|getaddrinfo|temporary failure in name resolution|nodename nor servname|i/o timeout|connection timed out|etimedout|connect timeout|connection reset|no route to host|host unreachable|network is unreachable|could not connect to|failed to connect to|unable to connect to|cannot connect to|dial tcp)`)
	dnsError        = regexp.MustCompile(`(?i)(bad address|could not resolve host|unknownhostexception|name does not resolve|no such host|could not translate host name|name or service not known|getaddrinfo|temporary failure in name resolution|nodename nor servname|enotfound)`)
	refusedError    = regexp.MustCompile(`(?i)(connection refused|econnrefused)`)
)

func ruleDependency(f *facts) []Cause {
	lfs, _ := f.logsMatching(dependencyError, 6)
	if len(lfs) == 0 {
		return nil
	}
	// Group by host; the first (newest) host is the main one.
	type group struct {
		host, port string
		lines      []logFact
	}
	var groups []*group
	byHost := map[string]*group{}
	for _, l := range lfs {
		h, p := extractHost(l.line.Text)
		g := byHost[h]
		if g == nil {
			g = &group{host: h, port: p}
			byHost[h] = g
			groups = append(groups, g)
		}
		g.lines = append(g.lines, l)
	}
	var out []Cause
	for _, g := range groups {
		for _, l := range g.lines {
			f.used["log/"+l.line.Text] = true
		}
		var cits []Citation
		for i, l := range g.lines {
			if i < 3 {
				cits = append(cits, l.citation())
			}
		}
		kind := "cannot connect to"
		switch all := g.lines[0].line.Text; {
		case dnsError.MatchString(all):
			kind = "cannot resolve"
		case refusedError.MatchString(all):
			kind = "connection refused by"
		}
		target := g.host
		if g.port != "" && target != "" {
			target += ":" + g.port
		}
		if target == "" {
			target = "a dependency"
		}
		c := Cause{Category: "Dependency", Citations: cits}

		// Which setting carries the host, and did the rollout change it?
		var changed *Change
		var setting string
		if g.host != "" {
			for _, ch := range f.changes("env") {
				if h, _ := hostOfValue(ch.To); h == g.host || strings.Contains(strings.ToLower(ch.To), g.host) {
					ch := ch
					changed, setting = &ch, ch.Key
					break
				}
			}
			if changed == nil {
				setting = f.settingFor(g.host)
			}
		}
		var host *HostRef
		for i := range f.rep.Evidence.Related.Hosts {
			if f.rep.Evidence.Related.Hosts[i].Host == g.host {
				host = &f.rep.Evidence.Related.Hosts[i]
			}
		}
		if host != nil {
			cits = append(cits, hostCitation(*host, f.ns()))
		}
		c.Citations = cits
		switch {
		case changed != nil:
			c.ID, c.Confidence = "dependency.endpoint-changed", High
			c.Title = fmt.Sprintf("Bad %s from the latest rollout: the app %s %s", setting, kind, target)
			c.Explanation = fmt.Sprintf("The logs show the app %s %s, and %s changed %s from %q to %q.", kind, target, f.revRef(), setting, changed.From, changed.To)
			if host != nil && host.InCluster && !host.Exists {
				c.Explanation += " " + noService(*host, f.ns()) + "."
			}
			c.Citations = append(c.Citations, f.changeCitation(*changed))
			c.Fixes = withFix([]Fix{{Title: fmt.Sprintf("Set %s back to its previous value", setting),
				Command: fmt.Sprintf("kubectl set env %s -n %s %s=%s", f.controller(), f.ns(), setting, shellQuote(changed.From))}}, f.rollbackFix())
		case host != nil && host.InCluster && !host.Exists:
			c.ID, c.Confidence = "dependency.service-missing", High
			c.Title = fmt.Sprintf("The app %s %s, and no such Service exists", kind, target)
			c.Explanation = fmt.Sprintf("The logs name %s, an in-cluster Service name, but %s.", g.host, strings.ToLower(noService(*host, f.ns())[:1])+noService(*host, f.ns())[1:])
			if setting != "" {
				c.Explanation += " The value comes from " + setting + "."
			}
			c.Fixes = []Fix{
				{Title: "Correct the host name in the app's configuration" + inSetting(setting), Command: "kubectl get services -A | grep " + strings.Split(g.host, ".")[0]},
				{Title: "Or create/restore the Service the app expects"},
			}
		case host != nil && host.Exists && host.Ready == 0:
			c.ID, c.Confidence = "dependency.no-endpoints", High
			svcNS, svcName, _ := strings.Cut(host.Service, "/")
			c.Title = fmt.Sprintf("Dependency %s has no ready endpoints", host.Service)
			c.Explanation = fmt.Sprintf("The app %s %s. The Service exists but no pod behind it is ready, so the dependency itself is down.", kind, target)
			c.Fixes = []Fix{
				{Title: "Diagnose the dependency's own workload", Command: fmt.Sprintf("kurix rca %s/%s", svcNS, svcName)},
				{Title: "Check the Service's selector matches the dependency's pod labels", Command: fmt.Sprintf("kubectl get endpointslices -n %s -l kubernetes.io/service-name=%s", svcNS, svcName)},
			}
		case host != nil && host.Exists && g.port != "" && !f.servicePort(host.Service, g.port):
			c.ID, c.Confidence = "dependency.wrong-port", High
			c.Title = fmt.Sprintf("The app connects to %s, but Service %s does not expose port %s", target, host.Service, g.port)
			c.Explanation = "The Service exists and has ready endpoints, but not on the port the app uses."
			c.Fixes = []Fix{{Title: "Use the Service's port in the app's configuration" + inSetting(setting)}}
		default:
			c.ID, c.Confidence = "dependency.unreachable", Medium
			c.Title = fmt.Sprintf("The app %s %s", kind, target)
			c.Explanation = "The logs show connection errors to this endpoint."
			if host != nil && host.Exists {
				c.Explanation += " The Service exists and has ready endpoints, so check NetworkPolicies and the dependency's own logs."
			} else if host == nil || !host.InCluster {
				c.Explanation += " It is outside the cluster: check its availability, DNS, firewall/security groups and egress."
			}
			if setting != "" {
				c.Explanation += " The value comes from " + setting + "."
			}
			c.Fixes = []Fix{
				{Title: "Check the dependency is up and reachable from the pod's network", Command: fmt.Sprintf("kubectl get networkpolicy -n %s", f.ns())},
			}
			if setting != "" {
				c.Fixes = append(c.Fixes, Fix{Title: "Verify " + setting + " points at the right endpoint"})
			}
		}
		out = append(out, c)
		if len(out) == 2 {
			break
		}
	}
	return out
}

func inSetting(s string) string {
	if s == "" {
		return ""
	}
	return " (" + s + ")"
}

func shellQuote(s string) string {
	if regexp.MustCompile(`^[A-Za-z0-9._:/@=-]+$`).MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// noService says which Service is missing, "No Service payments-db-v2
// exists in namespace application-dev".
func noService(h HostRef, ns string) string {
	name, svcNS := serviceOf(h.Host, ns)
	return fmt.Sprintf("No Service %s exists in namespace %s", name, svcNS)
}

func serviceOf(host, ns string) (name, namespace string) {
	parts := strings.Split(host, ".")
	if len(parts) >= 2 {
		return parts[0], parts[1]
	}
	return host, ns
}

func hostCitation(h HostRef, ns string) Citation {
	ref := "host " + h.Host
	switch {
	case !h.InCluster:
		return Citation{Source: "related", Ref: ref, Text: "not an in-cluster Service name (external endpoint)"}
	case !h.Exists:
		return Citation{Source: "related", Ref: ref, Text: strings.ToLower(noService(h, ns)[:1]) + noService(h, ns)[1:]}
	default:
		return Citation{Source: "related", Ref: "Service " + h.Service, Text: fmt.Sprintf("exists, %d ready endpoints", h.Ready)}
	}
}

// settingFor names the env var (or ConfigMap key) whose value holds host.
func (f *facts) settingFor(host string) string {
	tpl := f.w.template.Spec
	for _, c := range tpl.Containers {
		for _, e := range c.Env {
			if e.ValueFrom == nil && strings.Contains(strings.ToLower(e.Value), host) {
				return e.Name
			}
		}
	}
	for _, cm := range f.rep.Evidence.Related.ConfigMaps {
		for k, v := range cm.Values {
			if strings.Contains(strings.ToLower(v), host) {
				return "ConfigMap " + cm.Name + " key " + k
			}
		}
	}
	return ""
}

func (f *facts) servicePort(svc, port string) bool {
	ns, name, _ := strings.Cut(svc, "/")
	for _, s := range f.rep.Evidence.Related.Services {
		if s.Namespace == ns && s.Name == name {
			return strings.Contains(","+s.Ports, ","+port+"/")
		}
	}
	return true // unknown: do not claim a mismatch
}

// ---- application startup ----------------------------------------------------------

var appStartup = regexp.MustCompile(`(?i)(missing required|is required|not set|must be set|must be specified|undefined variable|invalid (configuration|config|value|argument|option)|unknown (flag|option|command)|permission denied|read-only file system|no such file or directory|cannot find module|modulenotfounderror|importerror|classnotfoundexception|nosuchmethoderror|exec format error|panic:|traceback \(most recent call last\)|unhandled exception|uncaught exception|exception in thread|fatal error|failed to (load|parse|read) (config|configuration)|address already in use|bind: )`)

func ruleAppStartup(f *facts) []Cause {
	if !f.crashing() {
		return nil
	}
	var lfs []logFact
	all, _ := f.logsMatching(appStartup, 8)
	for _, l := range all {
		if !f.used["log/"+l.line.Text] {
			lfs = append(lfs, l)
		}
	}
	if len(lfs) == 0 {
		return nil
	}
	first := lfs[0]
	c := Cause{ID: "app.startup-error", Category: "Application", Confidence: Medium,
		Title:       "The application fails at startup: " + summarize(first.line.Text),
		Explanation: "The container exits and its log shows this error just before; it is the application's own failure, not Kubernetes'.",
	}
	for i, l := range lfs {
		if i < 3 {
			c.Citations = append(c.Citations, l.citation())
		}
	}
	text := strings.ToLower(first.line.Text)
	for _, ch := range f.changes("env") {
		if key := strings.ToLower(ch.Key); key != "" && strings.Contains(text, key) {
			c.Citations = append(c.Citations, f.changeCitation(ch))
			c.ID, c.Confidence = "app.config-changed", High
		}
	}
	if c.ID == "app.config-changed" {
		c.Explanation += " The setting it complains about was changed by " + f.revRef() + "."
	} else if f.currentRevisionFailing() && len(f.changes("")) > 0 {
		for i, ch := range f.changes("") {
			if i < 4 {
				c.Citations = append(c.Citations, f.changeCitation(ch))
			}
		}
		c.Explanation += " The failing pods run " + f.revRef() + ", which changed the pod template (see the citations)."
	}
	c.Fixes = withFix([]Fix{{Title: "Fix the error the log reports (configuration, missing file, permissions)",
		Detail: "The full log: kubectl logs --previous", Command: fmt.Sprintf("kubectl logs -n %s %s -c %s --previous", f.ns(), first.pod, first.container)}}, f.rollbackIfCurrentFailing())
	return []Cause{c}
}

func summarize(s string) string {
	s = timestampPrefix.ReplaceAllString(s, "")
	if len(s) > 110 {
		s = s[:110] + "…"
	}
	return s
}

func (f *facts) crashing() bool {
	for _, cf := range f.containers {
		if cf.c.Reason == "CrashLoopBackOff" || cf.c.RestartCount > 0 || (cf.c.State == "Terminated" && cf.c.ExitCode != nil && *cf.c.ExitCode != 0) || cf.c.Reason == "Error" {
			return true
		}
	}
	return false
}

// currentRevisionFailing says the failing pods belong to the newest
// revision while an older one exists.
func (f *facts) currentRevisionFailing() bool {
	r := f.rollout()
	if r == nil || r.Previous == nil {
		return false
	}
	for _, pe := range f.rep.Evidence.Pods {
		if pe.Pod.Status != inspect.StatusHealthy && strings.HasSuffix(pe.Pod.Owner, "/"+r.Current.Name) {
			return true
		}
	}
	return false
}

func (f *facts) rollbackIfCurrentFailing() *Fix {
	if f.currentRevisionFailing() && len(f.changes("")) > 0 {
		return f.rollbackFix()
	}
	return nil
}

// ---- exit codes ---------------------------------------------------------------------

var execNotFound = regexp.MustCompile(`(?i)(executable file not found|no such file or directory|exec: .* not found|command not found)`)

func ruleExitCode(f *facts) []Cause {
	for _, cf := range f.containers {
		code := -1
		if cf.c.ExitCode != nil {
			code = int(*cf.c.ExitCode)
		}
		createErr := cf.c.Reason == "CreateContainerError" || cf.c.Reason == "RunContainerError" || cf.c.Reason == "StartError"
		if code != 126 && code != 127 && code != 128 && code != 139 && !(createErr && execNotFound.MatchString(cf.c.Message)) {
			continue
		}
		c := Cause{Category: "Application", Confidence: Medium, Citations: []Citation{cf.citation()}}
		switch {
		case code == 127 || code == 128 || createErr:
			c.ID, c.Title = "exit.command-not-found", fmt.Sprintf("Container %s's command does not exist in the image", cf.c.Name)
			c.Explanation = "Exit code 127 (or a create error) means the entrypoint or command could not be found."
		case code == 126:
			c.ID, c.Title = "exit.not-executable", fmt.Sprintf("Container %s's command is not executable", cf.c.Name)
			c.Explanation = "Exit code 126 means the command was found but could not be run (permissions or format)."
		case code == 139:
			c.ID, c.Title = "exit.segfault", fmt.Sprintf("Container %s crashes with a segmentation fault", cf.c.Name)
			c.Explanation = "Exit code 139 is SIGSEGV: the process accessed invalid memory (native library or architecture mismatch)."
		}
		for _, ch := range f.changes("") {
			if ch.Container == cf.c.Name && (ch.Field == "command" || ch.Field == "args" || ch.Field == "image") {
				c.Citations = append(c.Citations, f.changeCitation(ch))
				c.Confidence = High
			}
		}
		if c.Confidence == High {
			c.Explanation += " " + f.revRef() + " changed the container's command or image."
		}
		c.Fixes = withFix([]Fix{{Title: "Check the image's entrypoint and the pod's command/args", Command: fmt.Sprintf("kubectl get %s -n %s -o jsonpath='{%s.containers[*].command}'", f.controller(), f.ns(), f.specPath())}}, f.rollbackIfCurrentFailing())
		return []Cause{c}
	}
	return nil
}

// ---- nodes ----------------------------------------------------------------------------

func ruleNode(f *facts) []Cause {
	var out []Cause
	for _, pe := range f.rep.Evidence.Pods {
		if pe.Pod.Reason == "Evicted" {
			out = append(out, Cause{ID: "node.evicted", Category: "Node", Confidence: High,
				Title:       "Pods were evicted by the node: " + summarize(pe.Pod.Message),
				Explanation: "The kubelet evicted the pod to reclaim a resource the node was short of.",
				Citations:   []Citation{{Source: "status", Ref: "pod " + pe.Pod.Name, Text: "Evicted: " + pe.Pod.Message}},
				Fixes: []Fix{{Title: "Set requests that reflect real usage so the scheduler does not overcommit the node"},
					{Title: "Delete the evicted pods once fixed", Command: fmt.Sprintf("kubectl delete pod -n %s --field-selector=status.phase=Failed", f.ns())}},
			})
			break
		}
	}
	for _, n := range f.rep.Evidence.Related.Nodes {
		affected := false
		for _, pe := range f.rep.Evidence.Pods {
			if pe.Pod.Node == n.Name && pe.Pod.Status != inspect.StatusHealthy {
				affected = true
			}
		}
		if !affected {
			continue
		}
		cits := []Citation{{Source: "related", Ref: "Node " + n.Name, Text: fmt.Sprintf("Ready=%t, conditions: %s", n.Ready, strings.Join(n.Conditions, ", "))}}
		for _, e := range f.rep.Evidence.Events {
			if e.Object == "Node/"+n.Name && e.Type == "Warning" {
				cits = append(cits, eventCitation(e))
			}
		}
		switch {
		case !n.Ready:
			out = append(out, Cause{ID: "node.not-ready", Category: "Node", Confidence: High,
				Title:       "Node " + n.Name + " is NotReady",
				Explanation: "The pod runs on a node whose kubelet is not reporting Ready; its containers cannot be managed.",
				Citations:   cits,
				Fixes: []Fix{{Title: "Investigate the node (kubelet, network, instance health)", Command: "kubectl describe node " + n.Name},
					{Title: "Drain it so pods move to healthy nodes", Command: "kubectl drain " + n.Name + " --ignore-daemonsets --delete-emptydir-data"}},
			})
		case len(n.Conditions) > 0 && !f.haveHigh():
			out = append(out, Cause{ID: "node.pressure", Category: "Node", Confidence: Low,
				Title:       "Node " + n.Name + " reports " + strings.Join(n.Conditions, ", "),
				Explanation: "The node is short of a resource; this can slow or kill the pod's containers, but may not be the main cause.",
				Citations:   cits,
				Fixes:       []Fix{{Title: "Free capacity on the node or move the workload", Command: "kubectl top node " + n.Name}},
			})
		}
	}
	return out
}

// ---- probes ----------------------------------------------------------------------------

var probeMsg = regexp.MustCompile(`(?i)(liveness|readiness|startup) probe (failed|errored)`)

func ruleProbes(f *facts) []Cause {
	evs := f.eventsMatching([]string{"Unhealthy", "Killing", "ProbeWarning"}, regexp.MustCompile(`(?i)probe`), 3)
	if len(evs) == 0 {
		return nil
	}
	which := "readiness"
	for _, e := range evs {
		if m := probeMsg.FindStringSubmatch(e.Message); m != nil && strings.EqualFold(m[1], "liveness") {
			which = "liveness"
		} else if m != nil && which != "liveness" {
			which = strings.ToLower(m[1])
		}
	}
	c := Cause{ID: "probe." + which, Category: "Probes", Confidence: Medium, Citations: eventCitations(evs)}
	c.Title = fmt.Sprintf("The %s probe is failing", which)
	switch which {
	case "liveness":
		c.Explanation = "The kubelet restarts the container each time the liveness probe fails."
	case "startup":
		c.Explanation = "The startup probe does not pass in time, so the container is restarted before it is up."
	default:
		c.Explanation = "Pods are running but are not ready, so they receive no traffic."
	}
	for _, ch := range f.changes("") {
		if ch.Field == "probe" || ch.Field == "ports" {
			c.Citations = append(c.Citations, f.changeCitation(ch))
			c.Confidence, c.ID = High, "probe.changed"
			c.Explanation += " " + f.revRef() + " changed the probe or the container port."
		}
	}
	for _, other := range f.rep.Causes {
		if other.Confidence == High && other.Category != "Probes" {
			c.Confidence = Low
			c.Explanation += " This is probably a consequence of the higher-confidence cause above."
			break
		}
	}
	c.Fixes = withFix([]Fix{
		{Title: "Check the probe's path and port answer inside the container", Command: fmt.Sprintf("kubectl get %s -n %s -o jsonpath='{%s.containers[*].%sProbe}'", f.controller(), f.ns(), f.specPath(), which)},
		{Title: "If the app is slow to start, add a startupProbe or raise initialDelaySeconds"},
	}, nil)
	if c.ID == "probe.changed" {
		c.Fixes = withFix(c.Fixes, f.rollbackFix())
	}
	return []Cause{c}
}

// ---- rollout ----------------------------------------------------------------------------

func ruleRollout(f *facts) []Cause {
	r := f.rollout()
	if r == nil || r.Previous == nil || len(r.Changes) == 0 {
		return nil
	}
	stuck := false
	var cits []Citation
	if ws := f.rep.Evidence.Workload; ws != nil {
		for _, cond := range ws.Conditions {
			if strings.Contains(cond, "ProgressDeadlineExceeded") {
				stuck = true
				cits = append(cits, Citation{Source: "status", Ref: f.controller(), Text: cond})
			}
		}
	}
	if r.Previous.Ready > 0 && r.Current.Ready < r.Current.Replicas {
		stuck = true
		cits = append(cits, Citation{Source: "rollout", Ref: f.revRef(), Text: fmt.Sprintf("revision %d has %d/%d ready; revision %d still has %d ready", r.Current.Number, r.Current.Ready, r.Current.Replicas, r.Previous.Number, r.Previous.Ready)})
	}
	if !stuck && !f.currentRevisionFailing() {
		return nil
	}
	// Already explained by a cause that cites the rollout, or by a
	// certain cause.
	if f.haveHigh() {
		return nil
	}
	for _, c := range f.rep.Causes {
		for _, cit := range c.Citations {
			if cit.Source == "rollout" {
				return nil
			}
		}
	}
	for i, ch := range r.Changes {
		if i < 6 {
			cits = append(cits, f.changeCitation(ch))
		}
	}
	conf := Low
	title := fmt.Sprintf("The failures started with revision %d", r.Current.Number)
	expl := fmt.Sprintf("The failing pods run revision %d. No rule pins the failure on one change, but these are the changes from revision %d.", r.Current.Number, r.Previous.Number)
	if stuck {
		conf = Medium
		title = fmt.Sprintf("The rollout to revision %d is not becoming ready", r.Current.Number)
		expl = fmt.Sprintf("Pods of revision %d do not become ready while revision %d was serving. One of the changes below is the likely trigger.", r.Current.Number, r.Previous.Number)
	}
	return []Cause{{ID: "rollout.regression", Category: "Rollout", Confidence: conf, Title: title, Explanation: expl, Citations: cits,
		Fixes: withFix([]Fix{{Title: "Review the change", Command: fmt.Sprintf("kubectl rollout history %s -n %s --revision=%d", f.controller(), f.ns(), r.Current.Number)}}, f.rollbackFix())}}
}

func (f *facts) haveHigh() bool {
	for _, c := range f.rep.Causes {
		if c.Confidence == High {
			return true
		}
	}
	return false
}

// specPath is the JSONPath to the pod spec of the controller.
func (f *facts) specPath() string {
	switch f.w.ctrlKind {
	case "Pod":
		return ".spec"
	case "CronJob":
		return ".spec.jobTemplate.spec.template.spec"
	}
	return ".spec.template.spec"
}
