package onboard

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

// Tool is a local command Kurix needs for AWS access.
type Tool struct {
	Name    string `json:"name"`
	Path    string `json:"path,omitempty"`
	Version string `json:"version,omitempty"`
	OK      bool   `json:"ok"`
	Need    string `json:"need"`
	Hint    string `json:"hint,omitempty"`
}

// knownDirs are where the Windows installers put the AWS tools, for when
// a new PowerShell window has not picked up PATH yet.
func knownDirs() []string {
	if runtime.GOOS != "windows" {
		return []string{"/usr/local/bin", "/usr/local/sessionmanagerplugin/bin"}
	}
	pf := os.Getenv("ProgramFiles")
	if pf == "" {
		pf = `C:\Program Files`
	}
	return []string{filepath.Join(pf, "Amazon", "AWSCLIV2"), filepath.Join(pf, "Amazon", "SessionManagerPlugin", "bin")}
}

// LookTool finds a command on PATH or in the installers' default folders.
func LookTool(name string) string {
	if p, err := exec.LookPath(name); err == nil {
		if abs, err := filepath.Abs(p); err == nil {
			return abs
		}
		return p
	}
	exe := name
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	for _, d := range knownDirs() {
		p := filepath.Join(d, exe)
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}

var pluginVersionRE = regexp.MustCompile(`\d+\.\d+\.\d+(\.\d+)?`)

var awsVersionRE = regexp.MustCompile(`aws-cli/(\d+)\.(\S+)`)

// CheckTools reports the AWS CLI v2 and the Session Manager plugin.
func CheckTools(ctx context.Context) []Tool {
	aws := Tool{Name: "AWS CLI v2", Need: "EKS tokens for kubectl and Kurix, and SSM tunnels"}
	if p := LookTool("aws"); p != "" {
		aws.Path = p
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		out, _ := exec.CommandContext(ctx, p, "--version").CombinedOutput()
		if m := awsVersionRE.FindStringSubmatch(string(out)); m != nil {
			aws.Version = m[1] + "." + m[2]
			aws.OK = m[1] == "2"
			if !aws.OK {
				aws.Hint = "AWS CLI v1 found; install v2"
			}
		} else {
			aws.Hint = "could not read `aws --version`: " + strings.TrimSpace(string(out))
		}
	}
	if aws.Path == "" {
		aws.Hint = installHint("aws")
	}

	plugin := Tool{Name: "Session Manager plugin", Need: "SSM tunnels to private clusters through a bastion host"}
	if p := LookTool("session-manager-plugin"); p != "" {
		plugin.Path, plugin.OK = p, true
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		out, _ := exec.CommandContext(ctx, p, "--version").Output()
		plugin.Version = pluginVersionRE.FindString(string(out))
	} else {
		plugin.Hint = installHint("session-manager-plugin")
	}
	return []Tool{aws, plugin}
}

func installHint(name string) string {
	win := runtime.GOOS == "windows"
	switch name {
	case "aws":
		if win {
			return "winget install --id Amazon.AWSCLI -e  (then open a new PowerShell window)"
		}
		return "https://docs.aws.amazon.com/cli/latest/userguide/getting-started-install.html"
	default:
		if win {
			return "winget install --id Amazon.SessionManagerPlugin -e  (then open a new PowerShell window)"
		}
		return "https://docs.aws.amazon.com/systems-manager/latest/userguide/session-manager-working-with-install-plugin.html"
	}
}
