package onboard

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/eks"
	ekstypes "github.com/aws/aws-sdk-go-v2/service/eks/types"
)

// Progress reports how far discovery has got.
type Progress struct {
	Phase           string `json:"phase"`
	AccountsDone    int    `json:"accountsDone"`
	AccountsTotal   int    `json:"accountsTotal"`
	ClustersFound   int    `json:"clustersFound"`
	CurrentAccount  string `json:"currentAccount,omitempty"`
	RegionsScanned  int    `json:"regionsScanned"`
	ProblemsSoFar   int    `json:"problems"`
	AccountsWithEKS int    `json:"accountsWithEks"`
}

// Discoverer finds EKS clusters and bastion hosts across accounts.
type Discoverer struct {
	API   Factory
	SSO   SSOConfig
	Token func(context.Context) (string, error)
	// Regions to scan; empty means every region enabled in each account.
	Regions []string
	// Parallelism; defaults are gentle on AWS API rate limits.
	AccountWorkers int
	RegionWorkers  int
	Progress       func(Progress)
	// STS gives the credentials of accounts signed in with pasted keys.
	STS func(accountID string) aws.CredentialsProvider
	// Hints are Wayfinder client files, when the person has them: the
	// bastion they name for a cluster or account is tried first.
	Hints *WayfinderHints

	expired atomic.Bool // the SSO sign-in ran out during the scan
}

// noteAuth records an SSO sign-in that ran out, so the run stops with
// ErrSessionExpired instead of saving a result where every account failed.
func (d *Discoverer) noteAuth(err error) {
	if errors.Is(err, ErrNotSignedIn) {
		d.expired.Store(true)
	}
}

// Result is what one discovery run found.
type Result struct {
	Clusters        []Cluster
	Problems        []Problem
	AccountsScanned int
	ScannedAt       time.Time
}

// Run scans every account that is not skipped and has a role.
func (d *Discoverer) Run(ctx context.Context, accounts []Account) (*Result, error) {
	var todo []Account
	for _, a := range accounts {
		if !a.Skip && a.Role != "" {
			todo = append(todo, a)
		}
	}
	res := &Result{ScannedAt: time.Now().UTC()}
	if len(todo) == 0 {
		return res, fmt.Errorf("no accounts to scan: pick at least one account with a role")
	}
	aw, rw := d.AccountWorkers, d.RegionWorkers
	if aw <= 0 {
		aw = 6
	}
	if rw <= 0 {
		rw = 6
	}

	var mu sync.Mutex
	prog := Progress{Phase: "scanning", AccountsTotal: len(todo)}
	// Progress is reported under the lock, so callbacks see updates in
	// order and never run at the same time.
	report := func(f func(p *Progress)) {
		mu.Lock()
		defer mu.Unlock()
		f(&prog)
		if d.Progress != nil {
			d.Progress(prog)
		}
	}
	report(func(*Progress) {})

	sem := make(chan struct{}, aw)
	var wg sync.WaitGroup
	for _, a := range todo {
		wg.Add(1)
		go func(a Account) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-sem }()
			report(func(p *Progress) { p.CurrentAccount = a.Name })
			clusters, problems, regions := d.scanAccount(ctx, a, rw)
			mu.Lock()
			res.Clusters = append(res.Clusters, clusters...)
			res.Problems = append(res.Problems, problems...)
			res.AccountsScanned++
			mu.Unlock()
			report(func(p *Progress) {
				p.AccountsDone++
				p.RegionsScanned += regions
				p.ClustersFound += len(clusters)
				p.ProblemsSoFar += len(problems)
				if len(clusters) > 0 {
					p.AccountsWithEKS++
				}
			})
		}(a)
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if d.expired.Load() {
		return nil, ErrSessionExpired
	}
	sort.Slice(res.Clusters, func(i, j int) bool {
		a, b := res.Clusters[i], res.Clusters[j]
		if a.AccountName != b.AccountName {
			return strings.ToLower(a.AccountName) < strings.ToLower(b.AccountName)
		}
		if a.Region != b.Region {
			return a.Region < b.Region
		}
		return a.Name < b.Name
	})
	sort.Slice(res.Problems, func(i, j int) bool {
		if res.Problems[i].AccountID != res.Problems[j].AccountID {
			return res.Problems[i].AccountID < res.Problems[j].AccountID
		}
		return res.Problems[i].Region < res.Problems[j].Region
	})
	report(func(p *Progress) { p.Phase = "done"; p.CurrentAccount = "" })
	return res, nil
}

// scanAccount lists clusters in every region of one account.
func (d *Discoverer) scanAccount(ctx context.Context, a Account, workers int) ([]Cluster, []Problem, int) {
	creds := d.credsFor(a)
	problem := func(region, msg string) Problem { return Problem{AccountID: a.ID, Region: region, Message: msg} }

	regions := d.Regions
	if len(regions) == 0 {
		// DescribeRegions lists the regions enabled for this account. Ask a
		// region that is always on.
		out, err := d.API.EC2(accountConfig("us-east-1", creds)).DescribeRegions(ctx)
		if err != nil {
			d.noteAuth(err)
			return nil, []Problem{problem("", "could not list enabled regions ("+errText(err)+"); pick regions to scan instead")}, 0
		}
		regions = append(regions, out...)
		sort.Strings(regions)
	}

	var mu sync.Mutex
	var clusters []Cluster
	var problems []Problem
	sem := make(chan struct{}, workers)
	var wg sync.WaitGroup
	for _, region := range regions {
		wg.Add(1)
		go func(region string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			cs, ps := d.scanRegion(ctx, a, region, creds)
			mu.Lock()
			clusters = append(clusters, cs...)
			problems = append(problems, ps...)
			mu.Unlock()
		}(region)
	}
	wg.Wait()
	return clusters, problems, len(regions)
}

func (d *Discoverer) scanRegion(ctx context.Context, a Account, region string, creds aws.CredentialsProvider) ([]Cluster, []Problem) {
	cfg := accountConfig(region, creds)
	api := d.API.EKS(cfg)
	var problems []Problem
	problem := func(msg string) { problems = append(problems, Problem{AccountID: a.ID, Region: region, Message: msg}) }

	var names []string
	var next *string
	for {
		out, err := api.ListClusters(ctx, &eks.ListClustersInput{NextToken: next})
		if err != nil {
			d.noteAuth(err)
			// Regions an SCP blocks or that are not enabled are common and
			// not worth alarming anyone about.
			switch errCode(err) {
			case "UnrecognizedClientException", "InvalidClientTokenId", "AuthFailure", "OptInRequired":
				return nil, nil
			}
			problem("could not list EKS clusters: " + errText(err))
			return nil, problems
		}
		names = append(names, out.Clusters...)
		if next = out.NextToken; next == nil || *next == "" {
			break
		}
	}
	if len(names) == 0 {
		return nil, nil
	}
	cs, ps := d.describeNames(ctx, a, region, cfg, names)
	return cs, append(problems, ps...)
}

// describeNames reads the named clusters of one account and region, with
// the bastion candidates of those that need one.
func (d *Discoverer) describeNames(ctx context.Context, a Account, region string, cfg aws.Config, names []string) ([]Cluster, []Problem) {
	api := d.API.EKS(cfg)
	var problems []Problem
	problem := func(msg string) { problems = append(problems, Problem{AccountID: a.ID, Region: region, Message: msg}) }

	var instances []instance
	var instErr error
	instancesLoaded := false
	loadInstances := func() ([]instance, error) {
		if !instancesLoaded {
			instances, instErr = listInstances(ctx, d.API.EC2(cfg), d.API.SSM(cfg))
			instancesLoaded = true
		}
		return instances, instErr
	}

	var clusters []Cluster
	for _, name := range names {
		out, err := api.DescribeCluster(ctx, &eks.DescribeClusterInput{Name: aws.String(name)})
		if err != nil {
			problem(fmt.Sprintf("could not describe cluster %s: %s", name, errText(err)))
			continue
		}
		c := clusterFrom(a, region, out.Cluster)
		c.AccessEntry = accessEntry(ctx, api, c, a)
		if needsBastion(c) {
			ins, err := loadInstances()
			if err != nil {
				c.Notes = append(c.Notes, "could not search for bastion hosts: "+err.Error())
			} else {
				c.Bastions = rankBastions(ins, c)
				if id, name := d.Hints.BastionFor(c.AccountID, c.Name); id != "" || name != "" {
					c.Bastions = pinBastion(c.Bastions, ins, id, name)
				}
			}
		}
		recommend(&c)
		clusters = append(clusters, c)
	}
	return clusters, problems
}

func clusterFrom(a Account, region string, ec *ekstypes.Cluster) Cluster {
	c := Cluster{
		AccountID:   a.ID,
		AccountName: a.Name,
		Role:        a.Role,
		Region:      region,
		Name:        aws.ToString(ec.Name),
		Arn:         aws.ToString(ec.Arn),
		Version:     aws.ToString(ec.Version),
		Status:      string(ec.Status),
		Endpoint:    aws.ToString(ec.Endpoint),
	}
	c.ID = a.ID + "/" + region + "/" + c.Name
	if ec.CertificateAuthority != nil {
		c.CAData = aws.ToString(ec.CertificateAuthority.Data)
	}
	if v := ec.ResourcesVpcConfig; v != nil {
		c.PublicAccess = v.EndpointPublicAccess
		c.PrivateAccess = v.EndpointPrivateAccess
		c.PublicCIDRs = v.PublicAccessCidrs
		c.VpcID = aws.ToString(v.VpcId)
	}
	if ec.AccessConfig != nil {
		c.AuthMode = string(ec.AccessConfig.AuthenticationMode)
	}
	return c
}

// openToInternet reports whether the public endpoint accepts any address.
func openToInternet(c Cluster) bool {
	if !c.PublicAccess {
		return false
	}
	if len(c.PublicCIDRs) == 0 {
		return true
	}
	for _, cidr := range c.PublicCIDRs {
		if cidr == "0.0.0.0/0" {
			return true
		}
	}
	return false
}

// needsBastion: private-only endpoints, and public endpoints limited to
// some networks (this laptop may not be on them) that also have private
// access a bastion could use.
func needsBastion(c Cluster) bool {
	return c.PrivateAccess && !openToInternet(c)
}

func recommend(c *Cluster) {
	switch {
	case c.Endpoint == "" || c.CAData == "":
		c.Recommended = AccessUnreachable
		c.Notes = append(c.Notes, fmt.Sprintf("the cluster has no API endpoint yet (status %s)", c.Status))
	case openToInternet(*c):
		c.Recommended = AccessDirect
	case len(c.Bastions) > 0 && c.Bastions[0].Usable():
		c.Recommended = AccessSSM
		if c.PublicAccess {
			c.Notes = append(c.Notes, "the public endpoint only allows "+strings.Join(c.PublicCIDRs, ", ")+"; use Direct instead if this machine is on one of those networks")
		}
	case c.PublicAccess:
		c.Recommended = AccessDirect
		c.Notes = append(c.Notes, "the public endpoint only allows "+strings.Join(c.PublicCIDRs, ", ")+"; it works only from those networks")
	case !c.PrivateAccess:
		c.Recommended = AccessUnreachable
		c.Notes = append(c.Notes, "both public and private endpoint access are off")
	default:
		c.Recommended = AccessUnreachable
		if len(c.Bastions) == 0 {
			c.Notes = append(c.Notes, "private endpoint only, and no bastion host was found: tag an SSM-managed instance in "+c.VpcID+" with kurix:bastion=true, or name it *bastion*")
		} else {
			c.Notes = append(c.Notes, "private endpoint only, and no bastion host has an online SSM agent: start "+c.Bastions[0].ID+" or check its SSM agent and instance role")
		}
	}
	if c.AccessEntry == "missing" && c.Role == STSRole {
		c.Notes = append(c.Notes, "no EKS access entry was found for the signed-in identity: Kubernetes may refuse it until the cluster owner adds one")
	} else if c.AccessEntry == "missing" {
		c.Notes = append(c.Notes, "no EKS access entry was found for the "+c.Role+" role: Kubernetes may refuse it until the cluster owner adds one")
	}
}

// accessEntry checks whether the cluster grants the account's identity
// access through an EKS access entry. SSO roles are IAM roles named
// AWSReservedSSO_<permission set>_<suffix>; pasted credentials match the
// principal GetCallerIdentity reported.
func accessEntry(ctx context.Context, api EKSAPI, c Cluster, a Account) string {
	if c.AuthMode == string(ekstypes.AuthenticationModeConfigMap) || c.AuthMode == "" {
		return "unknown"
	}
	match := func(arn string) bool {
		return strings.Contains(strings.ToLower(arn), strings.ToLower("AWSReservedSSO_"+a.Role+"_"))
	}
	if a.Auth == AuthSTS {
		if a.Identity == "" {
			return "unknown"
		}
		match = func(arn string) bool { return PrincipalMatches(a.Identity, arn) }
	}
	var next *string
	for {
		out, err := api.ListAccessEntries(ctx, &eks.ListAccessEntriesInput{ClusterName: aws.String(c.Name), NextToken: next})
		if err != nil {
			return "unknown"
		}
		for _, arn := range out.AccessEntries {
			if match(arn) {
				return "found"
			}
		}
		if next = out.NextToken; next == nil || *next == "" {
			break
		}
	}
	if c.AuthMode == string(ekstypes.AuthenticationModeApiAndConfigMap) {
		return "unknown" // the aws-auth ConfigMap may still map the role
	}
	return "missing"
}

// instance is an EC2 instance with its SSM agent status.
type instance struct {
	id, name, state, ip, vpc, ssm string
	tags                          map[string]string
	launched                      time.Time
}

func listInstances(ctx context.Context, e EC2API, s SSMAPI) ([]instance, error) {
	all, err := e.DescribeInstances(ctx)
	if err != nil {
		return nil, fmt.Errorf("ec2 DescribeInstances: %s", errText(err))
	}
	ping, perr := s.PingStatuses(ctx)
	out := make([]instance, 0, len(all))
	for _, i := range all {
		in := instance{id: i.ID, name: i.Tags["Name"], state: i.State, ip: i.PrivateIP, vpc: i.VpcID, tags: i.Tags, ssm: "not managed", launched: i.Launched}
		if perr != nil {
			in.ssm = "unknown"
		} else if p, ok := ping[i.ID]; ok {
			in.ssm = p
		}
		out = append(out, in)
	}
	return out, nil
}

var bastionRE = regexp.MustCompile(`(?i)bastion|jump`)

// isNode reports whether the instance is a Kubernetes worker node.
func isNode(tags map[string]string) bool {
	for k := range tags {
		if strings.HasPrefix(k, "kubernetes.io/cluster/") || strings.HasPrefix(k, "karpenter.sh/") ||
			k == "eks:cluster-name" || k == "aws:eks:cluster-name" || k == "eks:nodegroup-name" {
			return true
		}
	}
	return false
}

// rankBastions picks instances that can forward to the cluster's private
// endpoint through SSM, best first:
//   - tagged kurix:bastion=true (the explicit choice),
//   - a Name or tag that says bastion or jump host,
//   - otherwise any SSM-online instance in the cluster's VPC that is not a node.
func rankBastions(all []instance, c Cluster) []Bastion {
	var out []Bastion
	for _, in := range all {
		b := Bastion{ID: in.id, Name: in.name, State: in.state, PrivateIP: in.ip, VpcID: in.vpc, SSM: in.ssm, SameVPC: in.vpc != "" && in.vpc == c.VpcID}
		var reasons []string
		if strings.EqualFold(in.tags["kurix:bastion"], "true") {
			b.Score += 100
			reasons = append(reasons, "tagged kurix:bastion=true")
		}
		named := false
		for k, v := range in.tags {
			if k == "kurix:bastion" {
				continue
			}
			if bastionRE.MatchString(v) || (k != "Name" && bastionRE.MatchString(k)) {
				named = true
				break
			}
		}
		if named {
			b.Score += 50
			reasons = append(reasons, "named or tagged as a bastion")
		}
		if b.Score == 0 {
			// Fallback candidates: same VPC, SSM online, not a node.
			if !b.SameVPC || in.ssm != "Online" || isNode(in.tags) {
				continue
			}
			reasons = append(reasons, "SSM-managed instance in the cluster's VPC")
		}
		if b.SameVPC {
			b.Score += 30
			reasons = append(reasons, "in the cluster's VPC")
		} else {
			reasons = append(reasons, "in another VPC ("+in.vpc+"); it needs a route to the cluster")
		}
		if in.ssm == "Online" {
			b.Score += 40
		}
		if in.state == "running" {
			b.Score += 10
		}
		b.Reason = strings.Join(reasons, "; ")
		out = append(out, b)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return out[i].Name < out[j].Name
	})
	if len(out) > 10 {
		out = out[:10]
	}
	return out
}

// PrincipalMatches reports whether an access entry's principal ARN is the
// IAM principal behind a caller ARN from sts:GetCallerIdentity:
//
//	arn:aws:iam::1:root                       -> arn:aws:iam::1:root
//	arn:aws:iam::1:user/path/name             -> the same user
//	arn:aws:sts::1:assumed-role/Name/session  -> arn:aws:iam::1:role[/path]/Name
func PrincipalMatches(caller, entry string) bool {
	caller, entry = strings.ToLower(caller), strings.ToLower(entry)
	if caller == entry {
		return true
	}
	parts := strings.SplitN(caller, ":", 6)
	if len(parts) != 6 {
		return false
	}
	acct, res := parts[4], parts[5]
	if !strings.HasPrefix(res, "assumed-role/") {
		return false
	}
	role := strings.SplitN(strings.TrimPrefix(res, "assumed-role/"), "/", 2)[0]
	ep := strings.SplitN(entry, ":", 6)
	if len(ep) != 6 || ep[4] != acct || !strings.HasPrefix(ep[5], "role/") {
		return false
	}
	name := ep[5][strings.LastIndex(ep[5], "/")+1:]
	return name == role
}

func (d *Discoverer) credsFor(a Account) aws.CredentialsProvider {
	if a.Auth == AuthSTS && d.STS != nil {
		return d.STS(a.ID)
	}
	return aws.NewCredentialsCache(roleCredentials{sso: d.API.SSO(d.SSO.Region), token: d.Token, accountID: a.ID, role: a.Role})
}

// DescribeOne reads one named cluster (read-only), for adding a cluster by
// hand that a scan did not list.
func (d *Discoverer) DescribeOne(ctx context.Context, a Account, region, name string) (*Cluster, error) {
	cs, ps := d.describeNames(ctx, a, region, accountConfig(region, d.credsFor(a)), []string{name})
	if len(cs) == 0 {
		if len(ps) > 0 {
			return nil, errors.New(ps[0].Message)
		}
		return nil, fmt.Errorf("cluster %s was not found in %s (%s)", name, a.Name, region)
	}
	return &cs[0], nil
}
