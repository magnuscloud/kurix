package demo

import (
	"context"
	"fmt"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/intstr"

	"github.com/magnuscloud/kurix/internal/inspect"
)

// scenario gives a demo app a rollout history: change turns the previous
// pod template into the current one.
type scenario struct {
	revision int64
	previous func(*corev1.PodSpec) // the template before the latest rollout
	change   func(*corev1.PodSpec) // the template now
}

func env(name, value string) corev1.EnvVar { return corev1.EnvVar{Name: name, Value: value} }

func secretEnv(name, secret, key string) corev1.EnvVar {
	return corev1.EnvVar{Name: name, ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
		LocalObjectReference: corev1.LocalObjectReference{Name: secret}, Key: key}}}
}

func limits(c *corev1.Container, cpuReq, memReq, memLimit string) {
	c.Resources = corev1.ResourceRequirements{
		Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse(cpuReq), corev1.ResourceMemory: resource.MustParse(memReq)},
		Limits:   corev1.ResourceList{corev1.ResourceMemory: resource.MustParse(memLimit)},
	}
}

func httpProbe(path string, port int) *corev1.Probe {
	return &corev1.Probe{ProbeHandler: corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{Path: path, Port: intstr.FromInt(port)}},
		PeriodSeconds: 10, TimeoutSeconds: 1, FailureThreshold: 3}
}

// scenarios are the demo's failure stories, each introduced by a rollout.
var scenarios = map[string]scenario{
	// A bad database endpoint shipped in the latest rollout.
	"payment-service": {
		revision: 4,
		previous: func(s *corev1.PodSpec) {
			c := &s.Containers[0]
			c.Image = "example.com/payment-service:2.4.0"
			c.Env = []corev1.EnvVar{env("DB_HOST", "payments-db.application-dev.svc.cluster.local"), env("DB_PORT", "5432"),
				env("DB_NAME", "payments"), secretEnv("DB_PASSWORD", "payments-db", "password"), env("LOG_LEVEL", "info")}
			limits(c, "250m", "256Mi", "512Mi")
			c.ReadinessProbe = httpProbe("/ready", 8080)
			c.Ports = []corev1.ContainerPort{{ContainerPort: 8080, Protocol: corev1.ProtocolTCP}}
		},
		change: func(s *corev1.PodSpec) {
			c := &s.Containers[0]
			c.Env = []corev1.EnvVar{env("DB_HOST", "payments-db-v2.application-dev.svc.cluster.local"), env("DB_PORT", "5432"),
				env("DB_NAME", "payments"), secretEnv("DB_PASSWORD", "payments-db", "password"), env("LOG_LEVEL", "info")}
			limits(c, "250m", "256Mi", "512Mi")
			c.ReadinessProbe = httpProbe("/ready", 8080)
			c.Ports = []corev1.ContainerPort{{ContainerPort: 8080, Protocol: corev1.ProtocolTCP}}
		},
	},
	// The memory limit was halved.
	"notification-worker": {
		revision: 3,
		previous: func(s *corev1.PodSpec) {
			limits(&s.Containers[0], "100m", "256Mi", "512Mi")
			s.Containers[0].Env = []corev1.EnvVar{env("QUEUE_URL", "amqp://rabbitmq.platform.svc:5672"), env("BATCH_SIZE", "500")}
		},
		change: func(s *corev1.PodSpec) {
			limits(&s.Containers[0], "100m", "128Mi", "256Mi")
			s.Containers[0].Env = []corev1.EnvVar{env("QUEUE_URL", "amqp://rabbitmq.platform.svc:5672"), env("BATCH_SIZE", "500")}
		},
	},
	// A typo in the image tag.
	"report-generator": {
		revision: 7,
		previous: func(s *corev1.PodSpec) { s.Containers[0].Image = "example.com/report-generator:1.4.2" },
		change:   func(s *corev1.PodSpec) {},
	},
	// A Secret key was renamed in the pod template but not in the Secret.
	"checkout-service": {
		revision: 2,
		previous: func(s *corev1.PodSpec) {
			s.Containers[0].Env = []corev1.EnvVar{env("DB_HOST", "checkout-db.application-dev.svc:5432"), secretEnv("DB_PASSWORD", "checkout-db", "db-password")}
		},
		change: func(s *corev1.PodSpec) {
			s.Containers[0].Env = []corev1.EnvVar{env("DB_HOST", "checkout-db.application-dev.svc:5432"), secretEnv("DB_PASSWORD", "checkout-db", "password")}
		},
	},
	// A request no node can fit.
	"spark-driver": {
		revision: 2,
		change:   func(s *corev1.PodSpec) { limits(&s.Containers[0], "2", "24Gi", "24Gi") },
	},
}

func replicaSet(d *appsv1.Deployment, name string, revision int64, replicas, ready int32, created metav1.Time) *appsv1.ReplicaSet {
	return &appsv1.ReplicaSet{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: d.Namespace, Name: name, CreationTimestamp: created,
			Annotations:     map[string]string{"deployment.kubernetes.io/revision": fmt.Sprint(revision)},
			OwnerReferences: []metav1.OwnerReference{{APIVersion: "apps/v1", Kind: "Deployment", Name: d.Name}},
		},
		Spec:   appsv1.ReplicaSetSpec{Replicas: &replicas, Template: *d.Spec.Template.DeepCopy()},
		Status: appsv1.ReplicaSetStatus{Replicas: replicas, ReadyReplicas: ready, AvailableReplicas: ready},
	}
}

func service(ns, name string, ready int32) *corev1.Service {
	return &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name},
		Spec: corev1.ServiceSpec{Selector: map[string]string{"app": name},
			Ports: []corev1.ServicePort{{Port: 80, TargetPort: intstr.FromInt(8080), Protocol: corev1.ProtocolTCP}}},
	}
}

func endpointSlice(ns, svc string, ready, notReady int, port int32) *discoveryv1.EndpointSlice {
	yes, no := true, false
	s := &discoveryv1.EndpointSlice{
		ObjectMeta:  metav1.ObjectMeta{Namespace: ns, Name: svc + "-abc12", Labels: map[string]string{discoveryv1.LabelServiceName: svc}},
		AddressType: discoveryv1.AddressTypeIPv4,
		Ports:       []discoveryv1.EndpointPort{{Port: &port}},
	}
	for i := 0; i < ready+notReady; i++ {
		r := &yes
		if i >= ready {
			r = &no
		}
		s.Endpoints = append(s.Endpoints, discoveryv1.Endpoint{Addresses: []string{fmt.Sprintf("10.244.2.%d", 10+i)}, Conditions: discoveryv1.EndpointConditions{Ready: r}})
	}
	return s
}

// extraObjects are the dependencies and the failing Job of the scenarios.
func extraObjects(now time.Time) []runtime.Object {
	ago := func(d time.Duration) metav1.Time { return metav1.NewTime(now.Add(-d)) }
	db := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Namespace: "application-dev", Name: "payments-db"},
		Spec:       corev1.ServiceSpec{Selector: map[string]string{"app": "payments-db"}, Ports: []corev1.ServicePort{{Port: 5432, Protocol: corev1.ProtocolTCP}}},
	}
	checkoutDB := db.DeepCopy()
	checkoutDB.Name, checkoutDB.Spec.Selector = "checkout-db", map[string]string{"app": "checkout-db"}
	// Values are placeholders; Kurix reads only the key names.
	secret := func(name string, keys ...string) *corev1.Secret {
		s := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "application-dev", Name: name}, Data: map[string][]byte{}}
		for _, k := range keys {
			s.Data[k] = []byte("demo-placeholder")
		}
		return s
	}

	backoff := int32(3)
	job := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Namespace: "analytics", Name: "ledger-reconcile-29071440", CreationTimestamp: ago(50 * time.Minute)},
		Spec: batchv1.JobSpec{BackoffLimit: &backoff, Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{RestartPolicy: corev1.RestartPolicyNever,
			Containers: []corev1.Container{{Name: "reconcile", Image: "example.com/ledger-reconcile:0.9.4"}}}}},
		Status: batchv1.JobStatus{Failed: 4, Conditions: []batchv1.JobCondition{{Type: batchv1.JobFailed, Status: corev1.ConditionTrue,
			Reason: "BackoffLimitExceeded", Message: "Job has reached the specified backoff limit"}}},
	}
	exit := int32(2)
	jobPod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: "analytics", Name: "ledger-reconcile-29071440-x7k2p", CreationTimestamp: ago(20 * time.Minute),
			OwnerReferences: []metav1.OwnerReference{{Kind: "Job", Name: job.Name}}},
		Spec: *job.Spec.Template.Spec.DeepCopy(),
		Status: corev1.PodStatus{Phase: corev1.PodFailed, ContainerStatuses: []corev1.ContainerStatus{{Name: "reconcile", Image: "example.com/ledger-reconcile:0.9.4",
			State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Reason: "Error", ExitCode: exit}}}}},
	}
	jobPod.Spec.NodeName = "ip-10-0-2-21"

	return []runtime.Object{
		db, endpointSlice("application-dev", "payments-db", 1, 0, 5432),
		checkoutDB, endpointSlice("application-dev", "checkout-db", 1, 0, 5432),
		endpointSlice("application-dev", "payment-service", 1, 1, 8080),
		endpointSlice("application-dev", "orders-api", 3, 0, 8080),
		endpointSlice("application-dev", "frontend", 2, 0, 8080),
		secret("payments-db", "password", "username"),
		secret("checkout-db", "db-password", "username"),
		job, jobPod,
		event("analytics", job.Name+".failed", "Job", job.Name, corev1.EventTypeWarning, "BackoffLimitExceeded",
			"Job has reached the specified backoff limit", "job-controller", 1, now.Add(-15*time.Minute)),
	}
}

// demoLogs are the synthetic container logs, by app and run.
var demoLogs = map[string]struct{ current, previous string }{
	"payment-service": {previous: `2026-12-10T08:41:02.114Z INFO  starting payment-service version=2.4.1 commit=9f1c2ab
2026-12-10T08:41:02.120Z INFO  config loaded: DB_HOST=payments-db-v2.application-dev.svc.cluster.local DB_PORT=5432 DB_NAME=payments
2026-12-10T08:41:02.131Z INFO  connecting to database
2026-12-10T08:41:07.140Z WARN  database not reachable, retrying (1/3)
2026-12-10T08:41:12.152Z WARN  database not reachable, retrying (2/3)
2026-12-10T08:41:17.163Z ERROR failed to connect to database: dial tcp: lookup payments-db-v2.application-dev.svc.cluster.local on 10.96.0.10:53: no such host
2026-12-10T08:41:17.163Z ERROR failed to connect to database: dial tcp: lookup payments-db-v2.application-dev.svc.cluster.local on 10.96.0.10:53: no such host
2026-12-10T08:41:17.164Z FATAL startup aborted: database unavailable
`},
	"notification-worker": {previous: `2026-12-10T08:30:00.010Z INFO  notification-worker 0.8.3 starting, batch size 500
2026-12-10T08:30:00.412Z INFO  connected to amqp://rabbitmq.platform.svc:5672
2026-12-10T08:30:14.902Z INFO  processing batch of 500 messages
2026-12-10T08:30:21.337Z WARN  heap usage 231Mi, approaching container memory limit
2026-12-10T08:30:24.118Z INFO  processing batch of 500 messages
`},
	"orders-api": {current: `2026-12-10T08:00:00.000Z INFO  listening on :8080
2026-12-10T08:00:05.000Z INFO  0 errors in the last minute
`},
	"ledger-reconcile": {current: `2026-12-10T08:20:01.000Z INFO  reconciling ledger for 2026-12-09
2026-12-10T08:20:44.000Z ERROR reconciliation mismatch: 42 ledger entries differ from the bank statement
2026-12-10T08:20:44.010Z INFO  exiting with status 2
`},
}

// Logs serves the demo cluster's container logs.
func Logs(_ context.Context, r inspect.LogRequest) (string, error) {
	for app, l := range demoLogs {
		if strings.HasPrefix(r.Pod, app+"-") {
			if r.Previous {
				if l.previous == "" {
					return "", fmt.Errorf("previous terminated container %q in pod %q not found", r.Container, r.Pod)
				}
				return l.previous, nil
			}
			if l.current == "" && l.previous != "" {
				return "", nil // waiting to restart: no current run
			}
			return l.current, nil
		}
	}
	return "2026-12-10T08:00:00.000Z INFO  started\n", nil
}
