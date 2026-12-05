// Package dash is the dashboard's account lines (/tokens/agents) worked out
// in Go, so the desktop app shows what the page shows (owner direction
// 2026-12-05: "Everything I see on the web, I want to see in the desktop app
// as well ... Amounts remaining, quotas, reset times"). It is a port of the
// page's src/components/agents/limits.ts (buildAccounts and the helpers it
// draws with) and is kept in step with it: the same rows in give the same
// accounts out. Pure, so it is tested as plain functions.
package dash

// Row is one plan window as GET /api/limits (and GET /api/fleet/limits)
// returns it: limits.ts's LimitRow.
type Row struct {
	ID       string `json:"id"`
	Provider string `json:"provider"`
	Source   string `json:"source"`
	Acct     string `json:"acct"`
	AcctQ    string `json:"acctQ"`
	Plan     string `json:"plan,omitempty"`
	// Window is session, week, extra, plan, resets, credit or another short
	// token the tool used.
	Window string `json:"window"`
	Scope  string `json:"scope,omitempty"`
	// Name is the organisation's name, Label the account email.
	Name        string   `json:"name,omitempty"`
	Label       string   `json:"label,omitempty"`
	Detail      string   `json:"detail,omitempty"`
	UsedPercent *float64 `json:"usedPercent,omitempty"`
	ResetsAt    *string  `json:"resetsAt,omitempty"`
	Count       *int     `json:"count,omitempty"`
	Remaining   *float64 `json:"remaining,omitempty"`
	Total       *float64 `json:"total,omitempty"`
	Currency    string   `json:"currency,omitempty"`
	ObservedAt  string   `json:"observedAt"`
	Status      string   `json:"status,omitempty"`
	Org         string   `json:"org,omitempty"`
	OrgKind     string   `json:"orgKind,omitempty"`
	QuotaSource string   `json:"quotaSource,omitempty"`
	Payer       *Payer   `json:"payer,omitempty"`
	// identityAcct is set by Build: a verified adapter has named this
	// account ID (limits.ts's identityAcct).
	identityAcct bool
}

// Payer is who pays for an account (owner-only): a short code such as ACME;
// a retired payer's accounts are winding down; Unknown: none is named yet
// and the code is ???.
type Payer struct {
	Code    string `json:"code"`
	Name    string `json:"name"`
	Retired bool   `json:"retired,omitempty"`
	Unknown bool   `json:"unknown,omitempty"`
}
