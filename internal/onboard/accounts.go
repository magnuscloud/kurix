package onboard

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sso"
)

// DefaultRolePreference picks the role used for discovery when an account
// offers several: read-only permission sets first, admin last.
var DefaultRolePreference = []string{"readonly", "viewonly", "read", "view", "eks", "developer", "poweruser", "admin"}

// PickRole chooses a role by preference (case-insensitive substring
// match, in order), falling back to the first role alphabetically.
func PickRole(roles []string, pref []string) string {
	if len(roles) == 0 {
		return ""
	}
	if len(pref) == 0 {
		pref = DefaultRolePreference
	}
	norm := func(s string) string {
		return strings.ToLower(strings.NewReplacer("-", "", "_", "", " ", "").Replace(s))
	}
	for _, p := range pref {
		p = norm(p)
		for _, r := range roles {
			if strings.Contains(norm(r), p) {
				return r
			}
		}
	}
	sorted := append([]string(nil), roles...)
	sort.Strings(sorted)
	return sorted[0]
}

// ListAccounts lists every account and role the signed-in user can use.
func ListAccounts(ctx context.Context, api SSOAPI, token string) ([]Account, error) {
	var accounts []Account
	var next *string
	for {
		out, err := api.ListAccounts(ctx, &sso.ListAccountsInput{AccessToken: aws.String(token), MaxResults: aws.Int32(100), NextToken: next})
		if err != nil {
			if errCode(err) == "UnauthorizedException" {
				return nil, ErrSessionExpired
			}
			return nil, fmt.Errorf("listing AWS accounts: %s", errText(err))
		}
		for _, a := range out.AccountList {
			accounts = append(accounts, Account{ID: aws.ToString(a.AccountId), Name: aws.ToString(a.AccountName), Email: aws.ToString(a.EmailAddress)})
		}
		if next = out.NextToken; next == nil || *next == "" {
			break
		}
	}

	// Roles per account, a few accounts at a time.
	var wg sync.WaitGroup
	var mu sync.Mutex
	var firstErr error
	sem := make(chan struct{}, 8)
	for i := range accounts {
		wg.Add(1)
		go func(a *Account) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			var next *string
			for {
				out, err := api.ListAccountRoles(ctx, &sso.ListAccountRolesInput{AccessToken: aws.String(token), AccountId: aws.String(a.ID), MaxResults: aws.Int32(100), NextToken: next})
				if err != nil {
					mu.Lock()
					if errCode(err) == "UnauthorizedException" {
						firstErr = ErrSessionExpired
					} else if firstErr == nil {
						firstErr = fmt.Errorf("listing roles in %s: %s", a.ID, errText(err))
					}
					mu.Unlock()
					return
				}
				for _, r := range out.RoleList {
					a.Roles = append(a.Roles, aws.ToString(r.RoleName))
				}
				if next = out.NextToken; next == nil || *next == "" {
					break
				}
			}
			sort.Strings(a.Roles)
		}(&accounts[i])
	}
	wg.Wait()
	if firstErr != nil && len(accounts) > 0 && allRoleless(accounts) {
		return nil, firstErr
	}
	sort.Slice(accounts, func(i, j int) bool {
		return strings.ToLower(accounts[i].Name) < strings.ToLower(accounts[j].Name)
	})
	return accounts, nil
}

func allRoleless(as []Account) bool {
	for _, a := range as {
		if len(a.Roles) > 0 {
			return false
		}
	}
	return true
}

// MergeAccounts keeps the user's earlier role and skip choices for accounts
// that are still listed, and picks a role for new ones.
func MergeAccounts(fresh, saved []Account, pref []string) []Account {
	old := map[string]Account{}
	for _, a := range saved {
		old[a.ID] = a
	}
	for i := range fresh {
		a := &fresh[i]
		if o, ok := old[a.ID]; ok {
			a.Skip = o.Skip
			if contains(a.Roles, o.Role) {
				a.Role = o.Role
			}
		}
		if a.Role == "" {
			a.Role = PickRole(a.Roles, pref)
		}
	}
	// Accounts signed in with pasted keys are not in the SSO listing.
	listed := map[string]bool{}
	for _, a := range fresh {
		listed[a.ID] = true
	}
	for _, a := range saved {
		if a.Auth == AuthSTS && !listed[a.ID] {
			fresh = append(fresh, a)
		}
	}
	return fresh
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
