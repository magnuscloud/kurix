package onboard

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	"sigs.k8s.io/yaml"
)

// Wayfinder is a sibling tool whose client files (~/.wayfinder/clients/*.yaml)
// already say how an engineer signs in to a client's AWS org and which bastion
// host reaches each account's private clusters. Kurix reads those files, never
// writes them, so one description of the org serves both tools.

// WFAccount is an account entry of a Wayfinder client file.
type WFAccount struct {
	Name        string `json:"name"`
	ID          string `json:"id"`
	Region      string `json:"region"`
	Role        string `json:"role"`
	Bastion     string `json:"bastion"`
	BastionName string `json:"bastion_name"`
}

type wfResource struct {
	Type    string `json:"type"`
	Account string `json:"account"`
	Cluster string `json:"cluster"`
	Mode    string `json:"mode"`
	Via     string `json:"via"`
	ViaName string `json:"via_name"`
}

type wfClient struct {
	Client string `json:"client"`
	Auth   struct {
		SSO struct {
			StartURL string `json:"start_url"`
			Region   string `json:"region"`
		} `json:"sso"`
	} `json:"auth"`
	Accounts  []WFAccount  `json:"accounts"`
	Resources []wfResource `json:"resources"`
}

// WayfinderHints is what Kurix learned from the Wayfinder client files.
type WayfinderHints struct {
	Files    []string
	SSO      SSOConfig
	Accounts map[string]WFAccount // by account ID
	clusters map[string]wfResource
	names    map[string]string // account name -> ID
}

// WayfinderDirs are the places Wayfinder keeps client files.
func WayfinderDirs() []string {
	var dirs []string
	if h := os.Getenv("WAYFINDER_HOME"); h != "" {
		dirs = append(dirs, filepath.Join(h, "clients"))
	}
	if home, err := os.UserHomeDir(); err == nil {
		dirs = append(dirs, filepath.Join(home, ".wayfinder", "clients"))
	}
	return dirs
}

// LoadWayfinder reads every client file in dirs (WayfinderDirs when none are
// given). It returns nil when there are none; files it cannot read are skipped.
func LoadWayfinder(dirs ...string) *WayfinderHints {
	if len(dirs) == 0 {
		dirs = WayfinderDirs()
	}
	h := &WayfinderHints{Accounts: map[string]WFAccount{}, clusters: map[string]wfResource{}, names: map[string]string{}}
	for _, dir := range dirs {
		ents, _ := os.ReadDir(dir)
		sort.Slice(ents, func(i, j int) bool { return ents[i].Name() < ents[j].Name() })
		for _, e := range ents {
			ext := strings.ToLower(filepath.Ext(e.Name()))
			if e.IsDir() || (ext != ".yaml" && ext != ".yml" && ext != ".json") {
				continue
			}
			b, err := os.ReadFile(filepath.Join(dir, e.Name()))
			if err != nil {
				continue
			}
			var c wfClient
			if yaml.Unmarshal(b, &c) != nil {
				continue
			}
			h.add(c, filepath.Join(dir, e.Name()))
		}
	}
	if len(h.Files) == 0 {
		return nil
	}
	return h
}

func (h *WayfinderHints) add(c wfClient, file string) {
	h.Files = append(h.Files, file)
	if h.SSO.StartURL == "" && c.Auth.SSO.StartURL != "" {
		h.SSO = SSOConfig{StartURL: strings.TrimSpace(c.Auth.SSO.StartURL), Region: strings.TrimSpace(c.Auth.SSO.Region)}
	}
	for _, a := range c.Accounts {
		if a.ID == "" {
			continue
		}
		h.Accounts[a.ID] = a
		h.names[a.Name] = a.ID
	}
	for _, r := range c.Resources {
		if r.Type != "eks" || r.Cluster == "" {
			continue
		}
		if id := h.names[r.Account]; id != "" {
			h.clusters[id+"/"+r.Cluster] = r
		}
	}
}

// BastionFor is the instance (by ID or Name tag) Wayfinder tunnels through
// for a cluster: the cluster's own via, else its account's bastion.
func (h *WayfinderHints) BastionFor(accountID, cluster string) (id, name string) {
	if h == nil {
		return "", ""
	}
	if r, ok := h.clusters[accountID+"/"+cluster]; ok && (r.Via != "" || r.ViaName != "") {
		return r.Via, r.ViaName
	}
	a := h.Accounts[accountID]
	return a.Bastion, a.BastionName
}

// RoleFor is the role Wayfinder signs in to the account with.
func (h *WayfinderHints) RoleFor(accountID string) string {
	if h == nil {
		return ""
	}
	return h.Accounts[accountID].Role
}

// pinBastion puts the bastion a Wayfinder client file names first among a
// cluster's candidates. The instance is looked up by ID or Name tag; one that
// the listing did not show (no permission to list it) is added unverified.
func pinBastion(list []Bastion, all []instance, id, name string) []Bastion {
	if id == "" && name == "" {
		return list
	}
	var pin *Bastion
	for _, in := range all {
		if (id != "" && in.id == id) || (id == "" && name != "" && in.name == name) {
			if in.state == "terminated" {
				continue
			}
			b := Bastion{ID: in.id, Name: in.name, State: in.state, PrivateIP: in.ip, VpcID: in.vpc, SSM: in.ssm}
			if pin == nil || in.state == "running" {
				pin = &b
			}
		}
	}
	reason := "the bastion named in your Wayfinder client file"
	if pin == nil {
		if id == "" {
			return list // a Name tag nothing in this account carries
		}
		pin = &Bastion{ID: id, State: "running", SSM: "Online"}
		reason += " (not seen in the EC2 listing, so not verified)"
	}
	pin.Reason, pin.Score = reason, 10000
	out := []Bastion{*pin}
	for _, b := range list {
		if b.ID != pin.ID {
			out = append(out, b)
		}
	}
	return out
}
