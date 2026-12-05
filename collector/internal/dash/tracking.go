package dash

import (
	"bytes"
	"encoding/json"
	"strings"
)

// Which accounts the owner tracks on the limits page; its "Other" list holds
// the rest. The page saves each choice under the account's tracking key
// (limits.ts accountTrackingKey, or an earlier key for an older choice) and
// keeps the same choices on the server, which GET /api/fleet/limits returns,
// so the desktop app groups its accounts as the page does (owner direction
// 2026-12-05).

// jsonKey is JSON.stringify of a list of strings: no HTML escaping, as the
// page writes it.
func jsonKey(parts ...string) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if enc.Encode(parts) != nil {
		return ""
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// orgIdentity is a Team or Enterprise organisation's identity in keys: its
// hash, else (older rows) its name.
func orgIdentity(a Account) string {
	if a.OrgID != "" {
		return a.OrgID
	}
	return strings.ToLower(strings.TrimSpace(a.Org))
}

// TrackingKey is the page's accountTrackingKey.
func TrackingKey(a Account) string {
	email := strings.ToLower(strings.TrimSpace(a.Email))
	if strings.HasPrefix(a.Identity, a.Provider+"|account:") {
		return jsonKey(a.Provider, "account", a.Key)
	}
	base := []string{a.Provider, "account", a.Key}
	if email != "" {
		base = []string{a.Provider, "email", email}
	}
	if email == "" || a.OrgKind == "" {
		return jsonKey(base...)
	}
	if namedKind(a.OrgKind) {
		if org := orgIdentity(a); org != "" {
			return jsonKey(append(base, a.OrgKind, org)...)
		}
	}
	return jsonKey(append(base, a.OrgKind)...)
}

// earlierTrackingKeys are the page's earlierTrackingKeys: keys a choice may
// have been saved under before, newest first.
func earlierTrackingKeys(a Account) []string {
	email := strings.ToLower(strings.TrimSpace(a.Email))
	if strings.HasPrefix(a.Identity, a.Provider+"|account:") && strings.TrimSpace(a.Email) != "" {
		return []string{jsonKey(a.Provider, "email", email)}
	}
	if a.OrgKind == "" {
		return nil
	}
	if email == "" {
		return []string{jsonKey(a.Provider, "account", a.Identity)}
	}
	var keys []string
	if name := strings.ToLower(strings.TrimSpace(a.Org)); namedKind(a.OrgKind) && name != "" && a.OrgID != "" {
		keys = append(keys, jsonKey(a.Provider, "email", email, a.OrgKind, name))
	}
	return append(keys, jsonKey(a.Provider, "email", email))
}

// Tracked is the page's trackedChoice: the saved choice, under today's key
// or an earlier one, else tracked (a new account lands among the tracked).
func Tracked(choices map[string]bool, a Account) bool {
	for _, k := range append([]string{TrackingKey(a)}, earlierTrackingKeys(a)...) {
		if v, ok := choices[k]; ok {
			return v
		}
	}
	return true
}
