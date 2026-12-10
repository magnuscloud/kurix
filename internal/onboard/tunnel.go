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
			return nil, &TunnelError{Bastion: c.Bastion, Output: t.Output(), Closed: true}
		case <-ctx.Done():
			t.Stop()
			return nil, ctx.Err()
		case <-time.After(400 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			t.Stop()
			return nil, &TunnelError{Bastion: c.Bastion, Output: t.Output(), Timeout: true}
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

// TunnelError is a tunnel that did not open, with what the AWS CLI printed.
type TunnelError struct {
	Bastion string
	Output  string
	Closed  bool
	Timeout bool
}

func (e *TunnelError) Error() string {
	if e.Timeout {
		return fmt.Sprintf("the SSM tunnel through %s did not open within 45s: %s", e.Bastion, e.Output)
	}
	return fmt.Sprintf("the SSM tunnel through %s closed: %s", e.Bastion, e.Output)
}

// Denied reports whether AWS refused this identity an SSM session on the
// instance (an IAM policy matter, so another instance may well be allowed).
func (e *TunnelError) Denied() bool {
	o := strings.ToLower(e.Output)
	return strings.Contains(o, "accessdenied") || strings.Contains(o, "is not authorized to perform")
}

// Offline reports whether the instance's SSM agent is not reachable.
func (e *TunnelError) Offline() bool {
	return strings.Contains(e.Output, "TargetNotConnected")
}

// SignedOut reports whether the credentials were missing or expired.
func (e *TunnelError) SignedOut() bool {
	o := strings.ToLower(e.Output)
	return strings.Contains(o, "expiredtoken") || strings.Contains(o, "token has expired") || strings.Contains(o, "unable to locate credentials") ||
		strings.Contains(o, "error loading sso") || strings.Contains(o, "sso session") || strings.Contains(o, "refresh token")
}

// maxBastionTries bounds how many instances are tried for one cluster.
const maxBastionTries = 4

// StartTunnelAuto opens the cluster's tunnel through its configured bastion
// and, when AWS refuses the signed-in role a session on that instance or the
// instance is offline, through the other bastion candidates found for the
// cluster. The returned tunnel's Bastion is the instance that worked; the
// caller should remember it. On failure the error says in plain words what
// happened and what to do next.
func StartTunnelAuto(ctx context.Context, p Paths, c Cluster) (*Tunnel, error) {
	// A bastion saved by Name tag is looked up now: it may have been replaced.
	if c.BastionName != "" {
		if id, ok := ResolveBastion(ctx, p, c); ok {
			c.Bastion = id
		}
	}
	cands := []string{c.Bastion}
	for _, b := range c.Bastions {
		if b.ID != "" && b.ID != c.Bastion && b.Usable() && len(cands) < maxBastionTries {
			cands = append(cands, b.ID)
		}
	}
	var tried []string
	var last error
	for _, id := range cands {
		cc := c
		cc.Bastion = id
		t, err := StartTunnel(ctx, p, cc)
		if err == nil {
			return t, nil
		}
		last = err
		var te *TunnelError
		if !errors.As(err, &te) || !(te.Denied() || te.Offline() || te.Timeout) || ctx.Err() != nil {
			break
		}
		tried = append(tried, id)
	}
	return nil, ExplainTunnel(c, last, tried)
}

// ExplainTunnel turns a tunnel failure into a message with a next step.
func ExplainTunnel(c Cluster, err error, tried []string) error {
	var te *TunnelError
	if !errors.As(err, &te) {
		return err
	}
	who := c.Role
	if who == "" || who == STSRole {
		who = "the signed-in identity"
	} else {
		who = "your " + who + " role"
	}
	switch {
	case te.SignedOut():
		return errors.New("your AWS sign-in has expired. Sign in again on the Connect AWS page, then reconnect to " + c.Name + ".")
	case te.Denied():
		list := te.Bastion
		if len(tried) > 1 {
			list = strings.Join(tried, ", ")
		}
		return fmt.Errorf("%s is not allowed to open an SSM session on %s, the bastion Kurix found for %s, and no other bastion in its network worked either. Ask your AWS admin which instance you are meant to tunnel through, then tag it kurix:bastion=true (or have them allow ssm:StartSession on it for %s) and scan again. Nothing was changed.", who, list, c.Name, who)
	case te.Offline():
		return fmt.Errorf("the SSM agent on %s is not reachable, so %s cannot be tunnelled to. Check that the instance is running and has the SSM agent and its instance role, or tag another instance kurix:bastion=true and scan again.", te.Bastion, c.Name)
	case te.Timeout:
		return fmt.Errorf("the tunnel through %s did not open in time. The instance may not have a network path to %s; tag another instance in its VPC kurix:bastion=true and scan again. AWS CLI said: %s", te.Bastion, c.Name, te.Output)
	}
	return err
}

// PortOpen reports whether something accepts connections on 127.0.0.1:port,
// which a live tunnel does and a dead one does not.
func PortOpen(port int) bool { return dialable(port) }

// ResolveBastion finds the running, SSM-online instance that carries the
// cluster's saved bastion Name tag in the cluster's VPC, the newest if there
// are several (after an Auto Scaling replacement). ok is false when it cannot
// say (no permission to list instances, or none match), and the caller falls
// back to the saved instance ID and the other candidates.
func ResolveBastion(ctx context.Context, p Paths, c Cluster) (string, bool) {
	if c.BastionName == "" {
		return "", false
	}
	creds, err := ClusterCredentials(p, c)
	if err != nil {
		return "", false
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cfg := accountConfig(c.Region, creds)
	all, err := listInstances(ctx, SDK{}.EC2(cfg), SDK{}.SSM(cfg))
	if err != nil {
		return "", false
	}
	return pickByName(all, c.BastionName, c.VpcID)
}

// pickByName chooses among instances by Name tag.
func pickByName(all []instance, name, vpc string) (string, bool) {
	var best *instance
	for i := range all {
		in := &all[i]
		if in.name != name || in.state != "running" || in.ssm != "Online" || (vpc != "" && in.vpc != "" && in.vpc != vpc) {
			continue
		}
		if best == nil || in.launched.After(best.launched) {
			best = in
		}
	}
	if best == nil {
		return "", false
	}
	return best.id, true
}
