package rca

import (
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

func TestReduceLog(t *testing.T) {
	log := strings.Join([]string{
		"2026-01-01T00:00:00Z INFO starting",
		"2026-01-01T00:00:01Z ERROR dial tcp 10.0.0.5:5432: connect: connection refused",
		"2026-01-01T00:00:02Z ERROR dial tcp 10.0.0.5:5432: connect: connection refused",
		"2026-01-01T00:00:03Z INFO 0 errors so far",
		"2026-01-01T00:00:04Z FATAL giving up",
	}, "\n")
	l := reduceLog("app", true, log)
	if l.Lines != 5 || len(l.ErrorLines) != 2 {
		t.Fatalf("lines %d, error lines %+v", l.Lines, l.ErrorLines)
	}
	if l.ErrorLines[0].N != 2 || l.ErrorLines[0].Repeat != 1 {
		t.Errorf("first error line %+v; want line 2 repeated once", l.ErrorLines[0])
	}
	if len(l.Tail) != 5 {
		t.Errorf("tail %d", len(l.Tail))
	}
}

func TestReduceLogKeepsNewest(t *testing.T) {
	var lines []string
	for i := 0; i < 40; i++ {
		lines = append(lines, "error number "+strings.Repeat("x", i))
	}
	l := reduceLog("app", false, strings.Join(lines, "\n"))
	if len(l.ErrorLines) != maxErrorLines || l.ErrorLines[len(l.ErrorLines)-1].N != 40 {
		t.Fatalf("kept %d lines, last %d", len(l.ErrorLines), l.ErrorLines[len(l.ErrorLines)-1].N)
	}
}

func TestExtractHost(t *testing.T) {
	cases := map[string][2]string{
		"dial tcp 10.0.0.5:5432: connect: connection refused":                                 {"10.0.0.5", "5432"},
		"dial tcp: lookup db.prod.svc.cluster.local on 10.96.0.10:53: no such host":           {"db.prod.svc.cluster.local", ""},
		`could not translate host name "orders-db" to address: Name or service not known`:     {"orders-db", ""},
		"Error: connect ECONNREFUSED redis:6379":                                              {"redis", "6379"},
		"failed to connect to postgres://app:secret@pg.data.svc:5432/app: connection refused": {"pg.data.svc", "5432"},
	}
	for line, want := range cases {
		h, p := extractHost(line)
		if h != want[0] || p != want[1] {
			t.Errorf("extractHost(%q) = %q, %q; want %q, %q", line, h, p, want[0], want[1])
		}
	}
}

func TestMaskValue(t *testing.T) {
	if got := maskValue("DB_PASSWORD", "hunter2"); strings.Contains(got, "hunter2") {
		t.Errorf("password shown: %q", got)
	}
	if got := maskValue("DATABASE_URL", "postgres://app:hunter2@db:5432/x"); strings.Contains(got, "hunter2") || !strings.Contains(got, "db:5432") {
		t.Errorf("URL not masked: %q", got)
	}
	if got := maskValue("DB_HOST", "db.prod"); got != "db.prod" {
		t.Errorf("plain value changed: %q", got)
	}
}

func TestDiffTemplatesNeverShowsSecretValues(t *testing.T) {
	a := corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: "app:1",
		Env: []corev1.EnvVar{{Name: "API_TOKEN", Value: "old-token"}, {Name: "DB_HOST", Value: "db-a"}}}}}}
	b := *a.DeepCopy()
	c := &b.Spec.Containers[0]
	c.Image = "app:2"
	c.Env = []corev1.EnvVar{{Name: "API_TOKEN", Value: "new-token"}, {Name: "DB_HOST", Value: "db-b"},
		{Name: "PW", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "s"}, Key: "k"}}}}
	c.Resources.Limits = corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("128Mi")}
	changes := diffTemplates(a, b)
	all := ""
	fields := map[string]bool{}
	for _, ch := range changes {
		all += ch.From + " " + ch.To + " "
		fields[ch.Field+"/"+ch.Key] = true
	}
	if strings.Contains(all, "token") {
		t.Errorf("token value in diff: %s", all)
	}
	for _, want := range []string{"image/", "env/DB_HOST", "env/PW", "resources/limits.memory"} {
		if !fields[want] {
			t.Errorf("missing change %s in %+v", want, changes)
		}
	}
	if !strings.Contains(all, "from Secret s key k") {
		t.Errorf("secret ref not shown as a reference: %s", all)
	}
}

func TestRealWorldDependencyWording(t *testing.T) {
	cases := map[string]string{
		`psql: error: could not translate host name "payments-db-v2" to address: Name does not resolve`: "payments-db-v2",
		"wget: bad address 'cache:6379'":                                          "cache",
		"curl: (6) Could not resolve host: orders-api":                            "orders-api",
		"Error: getaddrinfo ENOTFOUND mongo.data.svc":                             "mongo.data.svc",
		"java.net.UnknownHostException: kafka-0.kafka: Name or service not known": "kafka-0.kafka",
	}
	for line, want := range cases {
		if !dependencyError.MatchString(line) || !dnsError.MatchString(line) {
			t.Errorf("not a DNS dependency error: %q", line)
		}
		if h, _ := extractHost(line); h != want {
			t.Errorf("extractHost(%q) = %q, want %q", line, h, want)
		}
	}
}
