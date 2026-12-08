package evidence

import (
	"github.com/7-of-9/tokenmaxr/collector/internal/sources/antigravity"
)

// antigravity harvests applyAuthResult email lines from Antigravity's cli.log
// files (CLI and IDE/App). Credential files are never opened.
func (h *harvester) antigravity() bool {
	for _, path := range antigravity.LogFiles(h.o.Home) {
		if h.late() {
			return false
		}
		st, changed := h.changed(path)
		if !changed {
			continue
		}
		evs, err := antigravity.ParseAuthLog(path, st.ModTime())
		if err != nil {
			continue
		}
		h.marks[path] = Mark{Size: st.Size(), MtimeNs: st.ModTime().UnixNano(), Off: st.Size()}
		h.res.Files++
		if len(evs) == 0 {
			continue
		}
		distinct := map[string]bool{}
		for _, ev := range evs {
			distinct[ev.Email] = true
		}
		sole := len(distinct) == 1
		// Keep consecutive runs collapsed so repeated restarts of the same
		// account don't bloat state.json while preserving every switch.
		prevEmail := ""
		for _, ev := range evs {
			if ev.Email == prevEmail {
				continue
			}
			prevEmail = ev.Email
			a := h.hash(antigravity.ProviderName, ev.Email)
			if a == "" {
				continue
			}
			h.label(a, ev.Email)
			h.out(Record{
				Provider: antigravity.ProviderName,
				Kind:     KindSample,
				Source:   SrcAntigravityLog,
				Q:        QExact,
				Acct:     a,
				Sole:     sole,
				TS:       ev.TS.UTC(),
			})
		}
	}
	return true
}
