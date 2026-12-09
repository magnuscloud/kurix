package onboard

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"github.com/aws/aws-sdk-go-v2/aws"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Tunnel is an SSM port forward from 127.0.0.1:<port> to a private EKS
// API server, through a bastion host:
//
//	aws ssm start-session --target <bastion>
//	  --document-name AWS-StartPortForwardingSessionToRemoteHost
//	  --parameters host=<api host>,portNumber=443,localPortNumber=<port>
//
// No SSH keys and no inbound ports: the bastion's SSM agent dials out.
type Tunnel struct {
	Context string
	Port    int
	Bastion string

	cmd    *exec.Cmd
	out    *tail
	done   chan struct{}
	err    error
	region string
	creds  aws.CredentialsProvider // to end the SSM session on Stop
	job    jobHandle               // Windows: the job that kills the plugin with us
}

var sessionIDRE = regexp.MustCompile(`SessionId:\s*(\S+)`)

// SessionID is the SSM session the tunnel runs in, once the plugin has
// printed it.
func (t *Tunnel) SessionID() string {
	if t == nil || t.out == nil {
		return ""
	}
	if m := sessionIDRE.FindStringSubmatch(t.out.String()); m != nil {
		return strings.TrimRight(m[1], ".")
	}
	return ""
}

// TunnelArgs are the AWS CLI arguments for a cluster's tunnel.
func TunnelArgs(c Cluster) []string {
	return []string{"ssm", "start-session", "--target", c.Bastion,
		"--document-name", "AWS-StartPortForwardingSessionToRemoteHost",
		"--parameters", fmt.Sprintf("host=%s,portNumber=443,localPortNumber=%d", TunnelHost(c), c.LocalPort),
		"--region", c.Region}
}

// AWSEnv is the environment for AWS CLI calls on a cluster's behalf: the
// Kurix AWS config and profile, and none of the shell's own credentials.
func AWSEnv(base []string, p Paths, c Cluster) []string {
	drop := map[string]bool{"AWS_ACCESS_KEY_ID": true, "AWS_SECRET_ACCESS_KEY": true, "AWS_SESSION_TOKEN": true,
		"AWS_SECURITY_TOKEN": true, "AWS_PROFILE": true, "AWS_DEFAULT_PROFILE": true, "AWS_CONFIG_FILE": true, "AWS_SHARED_CREDENTIALS_FILE": true,
		"AWS_REGION": true, "AWS_DEFAULT_REGION": true, "AWS_PAGER": true}
	var env []string
	pathKey, pathVal := "PATH", ""
	for _, kv := range base {
		k, v, _ := strings.Cut(kv, "=")
		if drop[strings.ToUpper(k)] {
			continue
		}
		if strings.EqualFold(k, "PATH") {
			pathKey, pathVal = k, v
			continue
		}
		env = append(env, kv)
	}
	// The plugin may be installed but not yet on this window's PATH.
	dirs := []string{pathVal}
	if pl := LookTool("session-manager-plugin"); pl != "" {
		dirs = append(dirs, filepath.Dir(pl))
	}
	env = append(env, pathKey+"="+strings.Join(dirs, string(os.PathListSeparator)),
		"AWS_CONFIG_FILE="+p.AWSConfig, "AWS_SHARED_CREDENTIALS_FILE="+p.AWSCredentials, "AWS_PROFILE="+ProfileName(c.AccountID, c.Role),
		"AWS_REGION="+c.Region, "AWS_PAGER=")
	return env
}

// PortFree reports whether 127.0.0.1:port can be listened on.
func PortFree(port int) bool {
	l, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		return false
	}
	_ = l.Close()
	return true
}

// StartTunnel opens the cluster's tunnel and waits until the local port
// accepts connections (or fails).
func StartTunnel(ctx context.Context, p Paths, c Cluster) (*Tunnel, error) {
	if c.Access != AccessSSM || c.Bastion == "" || c.LocalPort == 0 {
		return nil, fmt.Errorf("%s does not use an SSM tunnel", c.Context)
	}
	awsCLI := LookTool("aws")
	if awsCLI == "" {
		return nil, errors.New("the AWS CLI v2 is needed for the SSM tunnel: " + installHint("aws"))
	}
	if LookTool("session-manager-plugin") == "" {
		return nil, errors.New("the Session Manager plugin is needed for the SSM tunnel: " + installHint("session-manager-plugin"))
	}
	if !PortFree(c.LocalPort) {
		// Maybe a tunnel from an earlier run (or `kurix tunnel`) is still up.
		if dialable(c.LocalPort) {
			return &Tunnel{Context: c.Context, Port: c.LocalPort, Bastion: c.Bastion}, nil
		}
		return nil, fmt.Errorf("local port %d for %s is in use by another program", c.LocalPort, c.Context)
	}
	t := &Tunnel{Context: c.Context, Port: c.LocalPort, Bastion: c.Bastion, out: &tail{max: 4096}, done: make(chan struct{}),
		region: c.Region}
	t.creds, _ = ClusterCredentials(p, c) // nil: the session just times out in AWS
	t.cmd = exec.Command(awsCLI, TunnelArgs(c)...)
	t.cmd.Env = AWSEnv(os.Environ(), p, c)
	t.cmd.Stdout, t.cmd.Stderr = t.out, t.out
	setProcessGroup(t.cmd)
	if err := t.cmd.Start(); err != nil {
		return nil, fmt.Errorf("starting the SSM tunnel: %w", err)
	}
	t.job = bindToParent(t.cmd)
	go func() { t.err = t.cmd.Wait(); close(t.done) }()

	deadline := time.Now().Add(45 * time.Second)
	for {
		if dialable(c.LocalPort) {
			return t, nil
		}
		select {
		case <-t.done:
			return nil, fmt.Errorf("the SSM tunnel through %s closed: %s", c.Bastion, t.Output())
		case <-ctx.Done():
			t.Stop()
			return nil, ctx.Err()
		case <-time.After(400 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			t.Stop()
			return nil, fmt.Errorf("the SSM tunnel through %s did not open within 45s: %s", c.Bastion, t.Output())
		}
	}
}

func dialable(port int) bool {
	conn, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(port), 500*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// Done is closed when the tunnel process exits (nil for a tunnel this
// process did not start).
func (t *Tunnel) Done() <-chan struct{} { return t.done }

// Owned reports whether this process started the tunnel.
func (t *Tunnel) Owned() bool { return t.cmd != nil }

// Output is the last lines the AWS CLI printed.
func (t *Tunnel) Output() string {
	if t.out == nil {
		return ""
	}
	s := strings.TrimSpace(t.out.String())
	if s == "" {
		return "no output (run `aws ssm start-session` by hand to see why)"
	}
	return s
}

// Stop closes the tunnel, including the plugin process the AWS CLI started,
// and ends the SSM session so it does not stay Active in AWS.
func (t *Tunnel) Stop() {
	if t == nil || t.cmd == nil || t.cmd.Process == nil {
		return
	}
	defer t.job.close()
	select {
	case <-t.done:
		return
	default:
	}
	id := t.SessionID()
	killTree(t.cmd)
	select {
	case <-t.done:
	case <-time.After(5 * time.Second):
	}
	if id != "" && t.creds != nil {
		// A direct signed API call: about 0.2 s, where the AWS CLI takes 2.
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		_ = ssmClient{newRPC(accountConfig(t.region, t.creds), "ssm")}.TerminateSession(ctx, id) // best effort: AWS ends idle sessions after 20 minutes
	}
}

// tail keeps the last max bytes written to it.
type tail struct {
	mu  sync.Mutex
	buf bytes.Buffer
	max int
}

func (w *tail) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buf.Write(p)
	if extra := w.buf.Len() - w.max; extra > 0 {
		w.buf.Next(extra)
	}
	return len(p), nil
}

func (w *tail) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}
