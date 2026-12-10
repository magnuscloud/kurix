package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/spf13/cobra"

	"github.com/magnuscloud/kurix/internal/connect"
	"github.com/magnuscloud/kurix/internal/onboard"
)

// awsEnv bundles what the aws subcommands need.
type awsEnv struct {
	paths onboard.Paths
	api   onboard.Factory
	auth  *onboard.Auth
}

func newAWSEnv() (*awsEnv, error) {
	paths, err := onboard.DefaultPaths()
	if err != nil {
		return nil, err
	}
	api := onboard.SDK{}
	auth, err := onboard.NewAuth(api)
	if err != nil {
		return nil, err
	}
	return &awsEnv{paths: paths, api: api, auth: auth}, nil
}

func newAWSCommand(g *globalOptions) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "aws",
		Short: "Connect Amazon EKS clusters through AWS SSO (IAM Identity Center)",
		Long: `Sign in once with AWS SSO, find the accounts that have EKS clusters,
discover the clusters and bastion hosts, and write kubeconfig contexts.

  kurix aws login --start-url https://my-org.awsapps.com/start --region eu-west-1
  kurix aws sts < keys.txt      # or: paste temporary credentials instead of SSO
  kurix aws discover            # every account and enabled region
  kurix aws configure --all     # write contexts to ~/.kurix/kubeconfig
  kurix contexts                # list them; kurix health --context <name>

Every AWS call is read-only, and nothing is written to any cluster.
Your own ~/.aws/config and ~/.kube/config are not changed.`,
	}
	cmd.AddCommand(newAWSTokenCommand(), newAWSLoginCommand(), newAWSSTSCommand(), newAWSStatusCommand(), newAWSLogoutCommand(),
		newAWSAccountsCommand(g), newAWSDiscoverCommand(g), newAWSClustersCommand(g), newAWSConfigureCommand(g))
	return cmd
}

func newAWSLoginCommand() *cobra.Command {
	var c onboard.SSOConfig
	var noBrowser bool
	cmd := &cobra.Command{
		Use:   "login",
		Short: "Sign in to AWS SSO in your browser",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			e, err := newAWSEnv()
			if err != nil {
				return err
			}
			st, err := onboard.LoadState(e.paths)
			if err != nil {
				return err
			}
			if c.StartURL == "" {
				c.StartURL = st.SSO.StartURL
			}
			if c.Region == "" {
				c.Region = st.SSO.Region
			}
			if c.StartURL == "" || c.Region == "" {
				return errors.New("pass --start-url (your SSO portal, e.g. https://my-org.awsapps.com/start) and --region (where IAM Identity Center runs)")
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			dev, err := e.auth.Start(ctx, c)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "Sign in to AWS SSO in your browser:\n\n  %s\n\nCheck that it shows this code: %s\n\nWaiting for you to approve (Ctrl+C to cancel)...\n", dev.VerificationURIComplete, dev.UserCode)
			if !noBrowser {
				openBrowser(dev.VerificationURIComplete)
			}
			tok, err := e.auth.Wait(ctx, dev)
			if err != nil {
				return err
			}
			if st.SSO.StartURL != "" && !strings.EqualFold(st.SSO.StartURL, c.StartURL) {
				st.Accounts, st.Problems = nil, nil
			}
			st.SSO = c
			accounts, err := onboard.ListAccounts(ctx, e.api.SSO(c.Region), tok.AccessToken)
			if err != nil {
				return err
			}
			st.Accounts = onboard.MergeAccounts(accounts, st.Accounts, nil)
			if err := onboard.SaveState(e.paths, st); err != nil {
				return err
			}
			fmt.Fprintf(out, "\nSigned in. You can use %d AWS accounts. Next: kurix aws discover\n", len(st.Accounts))
			return nil
		},
	}
	cmd.Flags().StringVar(&c.StartURL, "start-url", "", "AWS SSO start URL (remembered for next time)")
	cmd.Flags().StringVar(&c.Region, "region", "", "region of your IAM Identity Center (remembered for next time)")
	cmd.Flags().BoolVar(&noBrowser, "no-browser", false, "print the sign-in link instead of opening it")
	return cmd
}

// newAWSTokenCommand is what Kurix's kubeconfig runs for EKS credentials:
// `aws eks get-token`, cached until a minute before the token expires.
func newAWSTokenCommand() *cobra.Command {
	var cluster, region, awsCLI, output string
	cmd := &cobra.Command{
		Use:    "token",
		Short:  "Print a (cached) EKS token for kubeconfig exec; used by Kurix's kubeconfig",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			paths, err := onboard.DefaultPaths()
			if err != nil {
				return err
			}
			out, err := onboard.EKSToken(cmd.Context(), paths, awsCLI, cluster, region, os.Environ(), nil)
			if err != nil {
				return err
			}
			_, err = cmd.OutOrStdout().Write(out)
			return err
		},
	}
	cmd.Flags().StringVar(&cluster, "cluster-name", "", "EKS cluster name")
	cmd.Flags().StringVar(&region, "region", "", "AWS region")
	cmd.Flags().StringVar(&awsCLI, "aws", "", "path to the AWS CLI")
	cmd.Flags().StringVar(&output, "output", "json", "ignored; always json")
	_ = cmd.MarkFlagRequired("cluster-name")
	_ = cmd.MarkFlagRequired("region")
	return cmd
}

func newAWSSTSCommand() *cobra.Command {
	var name, file, forget string
	cmd := &cobra.Command{
		Use:   "sts",
		Short: "Sign in with pasted temporary AWS credentials instead of SSO",
		Long: `Paste the temporary credentials your AWS access portal shows (PowerShell,
bash, cmd or credentials-file lines, or the JSON from aws sts), then press
Ctrl+Z Enter (Windows) or Ctrl+D. Kurix checks them with
sts:GetCallerIdentity and keeps them in ~/.kurix/aws/credentials, readable
only by you. The account is then scanned by kurix aws discover.

  kurix aws sts --name sandbox
  kurix aws sts --file keys.txt
  kurix aws sts --forget 123456789012`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			e, err := newAWSEnv()
			if err != nil {
				return err
			}
			st, err := onboard.LoadState(e.paths)
			if err != nil {
				return err
			}
			if forget != "" {
				a := st.Account(forget)
				if a == nil || a.Auth != onboard.AuthSTS {
					return fmt.Errorf("no pasted credentials for account %s", forget)
				}
				var keep []onboard.Account
				for _, x := range st.Accounts {
					if x.ID != forget {
						keep = append(keep, x)
					}
				}
				st.Accounts = keep
				if err := onboard.RemoveSTS(e.paths, forget); err != nil {
					return err
				}
				if err := onboard.SaveState(e.paths, st); err != nil {
					return err
				}
				fmt.Fprintln(cmd.OutOrStdout(), "Forgot the pasted credentials for", forget)
				return nil
			}
			var text []byte
			if file != "" {
				text, err = os.ReadFile(file)
			} else {
				fmt.Fprintln(cmd.ErrOrStderr(), "Paste the credentials, then press Ctrl+Z Enter (Windows) or Ctrl+D:")
				text, err = io.ReadAll(io.LimitReader(cmd.InOrStdin(), 64<<10))
			}
			if err != nil {
				return err
			}
			c, err := onboard.ParseSTS(string(text))
			if err != nil {
				return err
			}
			id, err := onboard.VerifySTS(cmd.Context(), e.api, c)
			if err != nil {
				return err
			}
			acct := onboard.STSAccount(id, name, c)
			if old := st.Account(id.Account); old != nil {
				if old.UsesSSO() {
					return fmt.Errorf("account %s is already connected through AWS SSO", id.Account)
				}
				if name == "" {
					acct.Name = old.Name
				}
				*old = acct
			} else {
				st.Accounts = append(st.Accounts, acct)
			}
			if err := onboard.SaveSTS(e.paths, id.Account, c); err != nil {
				return err
			}
			_ = onboard.ClearTokenCache(e.paths)
			if err := onboard.SaveState(e.paths, st); err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "Signed in to account %s as %s.\n", id.Account, id.Arn)
			if !c.Temporary() {
				fmt.Fprintln(out, "Note: these are long-term access keys. Temporary (ASIA…) credentials are safer.")
			}
			fmt.Fprintln(out, "Next: kurix aws discover")
			return nil
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "a friendly name for the account (used in context names)")
	cmd.Flags().StringVar(&file, "file", "", "read the credentials from this file instead of the terminal")
	cmd.Flags().StringVar(&forget, "forget", "", "remove the pasted credentials for this account ID")
	return cmd
}

func newAWSStatusCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show the AWS sign-in, tools and configured clusters",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			e, err := newAWSEnv()
			if err != nil {
				return err
			}
			st, err := onboard.LoadState(e.paths)
			if err != nil {
				return err
			}
			p := newPrinter(cmd.OutOrStdout())
			if st.SSO.StartURL == "" {
				p.row("SSO", "not set up (kurix aws login --start-url ... --region ...)")
			} else {
				chk := e.auth.Check(st.SSO)
				if chk.State == onboard.SSORenewable {
					// Try the renewal, so the answer is signed in or expired.
					if _, err := e.auth.Token(cmd.Context(), st.SSO); err != nil && !errors.Is(err, onboard.ErrNotSignedIn) {
						p.row("SSO renewal", err.Error())
					}
					chk = e.auth.Check(st.SSO)
				}
				exp := chk.ExpiresAt.Local().Format(time.RFC1123)
				state := "signed out"
				switch chk.State {
				case onboard.SSOValid:
					state = "signed in, token until " + exp
					if chk.Renews {
						state += " (renews automatically while the SSO session lasts)"
					}
				case onboard.SSORenewable:
					state = "signed in, token renewal pending"
				case onboard.SSOExpired:
					state = "EXPIRED (" + exp + "); run kurix aws login again"
				}
				p.row("SSO", st.SSO.StartURL+" ("+st.SSO.Region+")", state)
			}
			configured := 0
			for _, c := range st.Clusters {
				if c.Configured {
					configured++
				}
			}
			for _, a := range st.Accounts {
				if a.Auth != onboard.AuthSTS {
					continue
				}
				state := "pasted credentials"
				if a.Expires != nil {
					if time.Now().After(*a.Expires) {
						state = "pasted credentials EXPIRED; run kurix aws sts again"
					} else {
						state += ", until " + a.Expires.Local().Format(time.RFC1123)
					}
				}
				p.row("STS "+a.ID, a.Identity, state)
			}
			p.row("Accounts", len(st.Accounts))
			p.row("Clusters", fmt.Sprintf("%d found, %d configured", len(st.Clusters), configured))
			for _, t := range onboard.CheckTools(cmd.Context()) {
				s := "missing: " + t.Hint
				if t.OK {
					s = "ok " + t.Version + " " + t.Path
				} else if t.Path != "" {
					s = t.Hint
				}
				p.row(t.Name, s)
			}
			p.row("Kubeconfig", e.paths.Kubeconfig)
			p.row("AWS config", e.paths.AWSConfig)
			return p.flush()
		},
	}
}

func newAWSLogoutCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "logout",
		Short: "Forget the cached AWS SSO token",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			e, err := newAWSEnv()
			if err != nil {
				return err
			}
			if err := e.auth.Logout(); err != nil {
				return err
			}
			_ = onboard.ClearTokenCache(e.paths)
			fmt.Fprintln(cmd.OutOrStdout(), "Signed out of AWS SSO.")
			return nil
		},
	}
}

// signedIn loads the state and a valid token.
func (e *awsEnv) signedIn(ctx context.Context) (*onboard.State, string, error) {
	st, err := onboard.LoadState(e.paths)
	if err != nil {
		return nil, "", err
	}
	if st.SSO.StartURL == "" {
		return nil, "", onboard.ErrNotSignedIn
	}
	tok, err := e.auth.Token(ctx, st.SSO)
	if err != nil {
		return nil, "", err
	}
	return st, tok.AccessToken, nil
}

func newAWSAccountsCommand(g *globalOptions) *cobra.Command {
	var refresh bool
	var roles []string
	var skip, only []string
	cmd := &cobra.Command{
		Use:   "accounts",
		Short: "List your AWS accounts and roles, and choose the role and accounts to scan",
		Long: `List the AWS accounts and roles your SSO sign-in can use.

  kurix aws accounts --role 123456789012=ReadOnlyAccess   # pick a role
  kurix aws accounts --only 123456789012,210987654321     # scan only these
  kurix aws accounts --skip 123456789012                  # leave one out`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := g.validateOutput(); err != nil {
				return err
			}
			e, err := newAWSEnv()
			if err != nil {
				return err
			}
			st, tok, err := e.signedIn(cmd.Context())
			if err != nil {
				return err
			}
			if refresh || len(st.Accounts) == 0 {
				fresh, err := onboard.ListAccounts(cmd.Context(), e.api.SSO(st.SSO.Region), tok)
				if err != nil {
					return err
				}
				st.Accounts = onboard.MergeAccounts(fresh, st.Accounts, nil)
			}
			for _, r := range roles {
				id, role, ok := strings.Cut(r, "=")
				a := st.Account(strings.TrimSpace(id))
				if !ok || a == nil {
					return fmt.Errorf("--role %q: use <account id>=<role>", r)
				}
				found := false
				for _, x := range a.Roles {
					found = found || x == role
				}
				if !found {
					return fmt.Errorf("account %s has no role %q (it has: %s)", a.ID, role, strings.Join(a.Roles, ", "))
				}
				a.Role = role
			}
			if len(only) > 0 {
				keep := splitList(only)
				for i := range st.Accounts {
					st.Accounts[i].Skip = !keep[st.Accounts[i].ID]
				}
			}
			for id := range splitList(skip) {
				if a := st.Account(id); a != nil {
					a.Skip = true
				}
			}
			if err := onboard.SaveState(e.paths, st); err != nil {
				return err
			}
			p := newPrinter(cmd.OutOrStdout())
			if g.output == "json" {
				return p.json(st.Accounts)
			}
			p.row("ACCOUNT", "NAME", "ROLE", "SCAN", "OTHER ROLES")
			for _, a := range st.Accounts {
				scan := "yes"
				if a.Skip {
					scan = "no"
				}
				var other []string
				for _, r := range a.Roles {
					if r != a.Role {
						other = append(other, r)
					}
				}
				p.row(a.ID, a.Name, a.Role, scan, strings.Join(other, ", "))
			}
			return p.flush()
		},
	}
	cmd.Flags().BoolVar(&refresh, "refresh", false, "list the accounts from AWS SSO again")
	cmd.Flags().StringArrayVar(&roles, "role", nil, "role to use for an account: <account id>=<role> (repeatable)")
	cmd.Flags().StringSliceVar(&only, "only", nil, "scan only these account IDs")
	cmd.Flags().StringSliceVar(&skip, "skip", nil, "do not scan these account IDs")
	return cmd
}

func splitList(in []string) map[string]bool {
	out := map[string]bool{}
	for _, s := range in {
		for _, x := range strings.Split(s, ",") {
			if x = strings.TrimSpace(x); x != "" {
				out[x] = true
			}
		}
	}
	return out
}

func newAWSDiscoverCommand(g *globalOptions) *cobra.Command {
	var regions []string
	cmd := &cobra.Command{
		Use:   "discover",
		Short: "Find the accounts and regions with EKS clusters, and bastion hosts for private ones",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := g.validateOutput(); err != nil {
				return err
			}
			e, err := newAWSEnv()
			if err != nil {
				return err
			}
			st, err := onboard.LoadState(e.paths)
			if err != nil {
				return err
			}
			needSSO := len(st.Accounts) == 0
			for _, a := range st.Accounts {
				needSSO = needSSO || (!a.Skip && a.UsesSSO())
			}
			tok := ""
			if needSSO {
				if st, tok, err = e.signedIn(cmd.Context()); err != nil {
					return err
				}
			}
			if len(st.Accounts) == 0 {
				fresh, err := onboard.ListAccounts(cmd.Context(), e.api.SSO(st.SSO.Region), tok)
				if err != nil {
					return err
				}
				st.Accounts = onboard.MergeAccounts(fresh, nil, nil)
			}
			if cmd.Flags().Changed("regions") {
				st.Regions = nil
				for r := range splitList(regions) {
					st.Regions = append(st.Regions, r)
				}
			}
			errOut := cmd.ErrOrStderr()
			last := time.Time{}
			tty := isTerminal(errOut)
			d := &onboard.Discoverer{API: e.api, SSO: st.SSO, Token: e.auth.TokenFunc(st.SSO), Regions: st.Regions,
				STS: func(id string) aws.CredentialsProvider { return onboard.STSProvider(e.paths, id) },
				Progress: func(p onboard.Progress) {
					if !tty && p.Phase != "done" {
						return // one summary line when the output is a log or a pipe
					}
					if time.Since(last) < time.Second && p.Phase != "done" {
						return
					}
					last = time.Now()
					fmt.Fprintf(errOut, "\rScanned %d/%d accounts, %d regions: %d clusters in %d accounts   ", p.AccountsDone, p.AccountsTotal, p.RegionsScanned, p.ClustersFound, p.AccountsWithEKS)
				}}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			res, err := d.Run(ctx, st.Accounts)
			fmt.Fprintln(errOut)
			if err != nil {
				return err
			}
			st.Clusters = onboard.MergeClusters(res.Clusters, st.Clusters)
			st.Problems, st.ScannedAt, st.ScannedAccounts = res.Problems, res.ScannedAt, res.AccountsScanned
			if err := onboard.SaveState(e.paths, st); err != nil {
				return err
			}
			if err := printClusters(cmd, g, st); err != nil {
				return err
			}
			if g.output != "json" {
				fmt.Fprintln(cmd.OutOrStdout(), "\nNext: kurix aws configure --all   (or name the clusters to configure)")
			}
			return nil
		},
	}
	cmd.Flags().StringSliceVar(&regions, "regions", nil, "regions to scan (default: every region enabled in each account); remembered")
	return cmd
}

func newAWSClustersCommand(g *globalOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "clusters",
		Short: "List the EKS clusters found by the last discovery",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := g.validateOutput(); err != nil {
				return err
			}
			e, err := newAWSEnv()
			if err != nil {
				return err
			}
			st, err := onboard.LoadState(e.paths)
			if err != nil {
				return err
			}
			return printClusters(cmd, g, st)
		},
	}
}

func printClusters(cmd *cobra.Command, g *globalOptions, st *onboard.State) error {
	p := newPrinter(cmd.OutOrStdout())
	if g.output == "json" {
		return p.json(map[string]any{"clusters": st.Clusters, "problems": st.Problems})
	}
	if len(st.Clusters) == 0 {
		fmt.Fprintf(cmd.OutOrStdout(), "No EKS clusters found in %d accounts.\n", st.ScannedAccounts)
	} else {
		p.row("ACCOUNT", "REGION", "CLUSTER", "VERSION", "ENDPOINT", "ACCESS", "BASTION", "CONTEXT")
		for _, c := range st.Clusters {
			access := c.Recommended
			if c.Configured && c.Access != c.Recommended {
				// The cluster changed since it was configured (e.g. its
				// endpoint went private): say so instead of the stale value.
				access = c.Access + " → " + c.Recommended + " (run configure)"
				if c.Recommended == onboard.AccessUnreachable {
					access = c.Access + " → unreachable"
				}
			}
			bastion := c.Bastion
			if bastion == "" && len(c.Bastions) > 0 {
				b := c.Bastions[0]
				bastion = strings.TrimSpace(b.ID + " " + b.Name + " (SSM " + b.SSM + ")")
			}
			p.row(c.AccountName, c.Region, c.Name, c.Version, endpointKind(c), access, dash(bastion), dash(c.Context))
		}
		if err := p.flush(); err != nil {
			return err
		}
		for _, c := range st.Clusters {
			for _, n := range c.Notes {
				fmt.Fprintf(cmd.OutOrStdout(), "  %s: %s\n", c.Name, n)
			}
		}
	}
	if len(st.Problems) > 0 {
		fmt.Fprintf(cmd.OutOrStdout(), "\n%d problems (accounts or regions that could not be read):\n", len(st.Problems))
		for _, pr := range st.Problems {
			fmt.Fprintf(cmd.OutOrStdout(), "  %s %s: %s\n", pr.AccountID, pr.Region, pr.Message)
		}
	}
	return nil
}

func endpointKind(c onboard.Cluster) string {
	switch {
	case c.PublicAccess && c.PrivateAccess:
		if len(c.PublicCIDRs) > 0 && !(len(c.PublicCIDRs) == 1 && c.PublicCIDRs[0] == "0.0.0.0/0") {
			return "public (limited) + private"
		}
		return "public + private"
	case c.PublicAccess:
		return "public"
	case c.PrivateAccess:
		return "private"
	}
	return "none"
}

func newAWSConfigureCommand(g *globalOptions) *cobra.Command {
	var all bool
	var access, bastions []string
	cmd := &cobra.Command{
		Use:   "configure [cluster ...]",
		Short: "Write kubeconfig contexts for discovered clusters (to ~/.kurix/kubeconfig)",
		Long: `Write kubeconfig contexts for discovered EKS clusters.

Clusters are named by cluster name, account/region/name, or ID. Private
clusters get an SSM tunnel through their bastion host; Kurix opens it
when it connects, or run: kurix tunnel <context>

  kurix aws configure --all
  kurix aws configure payments-prod --bastion payments-prod=i-0abc123def4567890
  kurix aws configure dev-eks --access dev-eks=direct`,
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := newAWSEnv()
			if err != nil {
				return err
			}
			st, err := onboard.LoadState(e.paths)
			if err != nil {
				return err
			}
			find := func(name string) *onboard.Cluster {
				for i := range st.Clusters {
					c := &st.Clusters[i]
					if c.ID == name || c.Name == name || onboard.ContextName(*c) == name {
						return c
					}
				}
				return nil
			}
			overrides := func(list []string, flag string) (map[string]string, error) {
				out := map[string]string{}
				for _, x := range list {
					k, v, ok := strings.Cut(x, "=")
					c := find(k)
					if !ok || c == nil {
						return nil, fmt.Errorf("--%s %q: use <cluster>=<value> with a discovered cluster", flag, x)
					}
					out[c.ID] = v
				}
				return out, nil
			}
			acc, err := overrides(access, "access")
			if err != nil {
				return err
			}
			bas, err := overrides(bastions, "bastion")
			if err != nil {
				return err
			}
			var sel []onboard.Selection
			var skipped []string
			if all {
				for _, c := range st.Clusters {
					if acc[c.ID] == "" && bas[c.ID] == "" && c.Recommended == onboard.AccessUnreachable {
						skipped = append(skipped, c.Name)
						continue
					}
					sel = append(sel, onboard.Selection{ID: c.ID, Access: acc[c.ID], Bastion: bas[c.ID]})
				}
			}
			for _, a := range args {
				c := find(a)
				if c == nil {
					return fmt.Errorf("no discovered cluster %q (see kurix aws clusters)", a)
				}
				sel = append(sel, onboard.Selection{ID: c.ID, Access: acc[c.ID], Bastion: bas[c.ID]})
			}
			for id, b := range bas {
				if acc[id] == "" {
					for i := range sel {
						if sel[i].ID == id && b != "" {
							sel[i].Access = onboard.AccessSSM
						}
					}
				}
			}
			if len(sel) == 0 {
				return errors.New("name the clusters to configure, or pass --all")
			}
			out, err := onboard.Configure(e.paths, st, sel, onboard.Tools{AWS: onboard.LookTool("aws"), Kurix: onboard.SelfPath()})
			if err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			p := newPrinter(w)
			p.row("CONTEXT", "ACCESS", "BASTION", "LOCAL PORT")
			for _, c := range out {
				port := "-"
				if c.Port != 0 {
					port = fmt.Sprint(c.Port)
				}
				p.row(c.Context, c.Access, dash(c.Bastion), port)
			}
			if err := p.flush(); err != nil {
				return err
			}
			if len(skipped) > 0 {
				fmt.Fprintf(w, "\nSkipped (no way to reach the API server; pass --bastion <cluster>=<instance id>): %s\n", strings.Join(skipped, ", "))
			}
			fmt.Fprintf(w, "\nWrote %s\nKurix picks these contexts up automatically: node kurix.cjs ui, or kurix health --context <context>\n", e.paths.Kubeconfig)
			if runtime.GOOS == "windows" {
				fmt.Fprintf(w, "For kubectl too (PowerShell):  $env:KUBECONFIG = \"%s\"\n", e.paths.Kubeconfig)
			} else {
				fmt.Fprintf(w, "For kubectl too:  export KUBECONFIG=\"%s\"\n", e.paths.Kubeconfig)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "configure every cluster that can be reached")
	cmd.Flags().StringArrayVar(&access, "access", nil, "access for a cluster: <cluster>=direct|ssm (repeatable)")
	cmd.Flags().StringArrayVar(&bastions, "bastion", nil, "bastion instance for a cluster: <cluster>=<instance id> (repeatable; implies ssm)")
	return cmd
}

func newContextsCommand(g *globalOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "contexts",
		Short: "List the kubeconfig contexts Kurix can use",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := g.validateOutput(); err != nil {
				return err
			}
			paths, err := onboard.DefaultPaths()
			if err != nil {
				return err
			}
			list, err := connect.New(g.kubeOptions(), paths, nil).Contexts()
			if err != nil {
				return err
			}
			p := newPrinter(cmd.OutOrStdout())
			if g.output == "json" {
				return p.json(list)
			}
			p.row("CURRENT", "NAME", "SOURCE", "ACCESS", "SERVER")
			for _, c := range list {
				cur := ""
				if c.Current {
					cur = "*"
				}
				access := c.Access
				if c.Bastion != "" {
					access += " via " + c.Bastion
				}
				p.row(cur, c.Name, c.Source, dash(access), c.Server)
			}
			return p.flush()
		},
	}
}

func newTunnelCommand(_ *globalOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "tunnel <context>",
		Short: "Keep the SSM tunnel to a private EKS cluster open (for kubectl)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			paths, err := onboard.DefaultPaths()
			if err != nil {
				return err
			}
			st, err := onboard.LoadState(paths)
			if err != nil {
				return err
			}
			c := st.ClusterByContext(args[0])
			if c == nil {
				return fmt.Errorf("%q is not a context configured by kurix aws configure", args[0])
			}
			if c.Access != onboard.AccessSSM {
				return fmt.Errorf("%s reaches the API server directly; it needs no tunnel", c.Context)
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			t, err := onboard.StartTunnelAuto(ctx, paths, *c)
			if err != nil {
				return err
			}
			defer t.Stop()
			if !t.Owned() {
				fmt.Fprintf(cmd.OutOrStdout(), "A tunnel for %s is already open on 127.0.0.1:%d.\n", c.Context, t.Port)
				return nil
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Tunnel open: 127.0.0.1:%d -> %s through %s.\nUse it with: kubectl --context %s get nodes   (KUBECONFIG=%s)\nPress Ctrl+C to close it.\n",
				t.Port, onboard.TunnelHost(*c), c.Bastion, c.Context, paths.Kubeconfig)
			select {
			case <-ctx.Done():
				return nil
			case <-t.Done():
				return fmt.Errorf("the tunnel closed: %s", t.Output())
			}
		},
	}
}

// openBrowser opens a URL without a shell. In WSL it opens the Windows
// browser. Failures are ignored: the link is printed too.
func openBrowser(url string) {
	var cmd *exec.Cmd
	switch {
	case runtime.GOOS == "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case runtime.GOOS == "darwin":
		cmd = exec.Command("open", url)
	case os.Getenv("WSL_DISTRO_NAME") != "":
		cmd = exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", "Start-Process $env:KURIX_URL")
		cmd.Env = append(os.Environ(), "KURIX_URL="+url, "WSLENV=KURIX_URL:"+os.Getenv("WSLENV"))
	default:
		cmd = exec.Command("xdg-open", url)
	}
	if err := cmd.Start(); err == nil {
		go func() { _ = cmd.Wait() }()
	}
}

// isTerminal reports whether w is a console, where \r redraws a line.
func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	st, err := f.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}
