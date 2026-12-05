package accountusage

import "testing"

// Only the profile's own browser is closed: its main process, not a
// helper, and not the browser of a profile whose folder name starts with it.
func TestBrowserOn(t *testing.T) {
	profile := `C:\Users\someone\AppData\Local\tokenmaxr\browser\claude`
	for _, c := range []struct {
		cmd  string
		want bool
	}{
		{`"C:\Program Files\Google\Chrome\Application\chrome.exe" --user-data-dir=C:\Users\someone\AppData\Local\tokenmaxr\browser\claude --no-first-run https://claude.ai/settings/usage`, true},
		{`chrome.exe "--user-data-dir=C:\Users\Someone\AppData\Local\tokenmaxr\browser\claude" --new-window`, true},
		{`chrome.exe --remote-debugging-port=0 --user-data-dir=C:\Users\someone\AppData\Local\tokenmaxr\browser\claude`, true},
		{`chrome.exe --user-data-dir=C:\Users\someone\AppData\Local\tokenmaxr\browser\claude-2 --no-first-run`, false},
		{`chrome.exe --type=renderer --user-data-dir=C:\Users\someone\AppData\Local\tokenmaxr\browser\claude`, false},
		{`chrome.exe --profile-directory=Default`, false},
		{``, false},
	} {
		if got := browserOn(c.cmd, profile); got != c.want {
			t.Errorf("%s: %v, want %v", c.cmd, got, c.want)
		}
	}
}
