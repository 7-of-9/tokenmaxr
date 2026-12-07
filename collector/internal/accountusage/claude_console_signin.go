package accountusage

// The page a Console sign-in opens on (owner report 2026-12-07: the window
// showed the Console's bare sign-in form beside a claude.ai tab that was
// signed in, and nothing said that the sign-in missing was the Console's:
// "I am fucking signed in ... This is a fucking joke"). It says that claude.ai
// is signed in, that what is left of the plan's API credit is only on the
// Console, which has a sign-in of its own, and as which account to sign in;
// its button copies that address and goes to the Console's sign-in page in
// the same tab. It is a file in the profile, written for each window.

import (
	"html"
	"strconv"
	"strings"
)

const consolePageFile = "tokenmaxr-console-sign-in.html"

// consoleSignInPage is the page for profile number slot and the account
// email ("" when not known). here: claude.ai is signed in in this profile
// (its usage page is the window's other tab); else the profile is for the
// Console alone, and another machine reads the account on claude.ai.
func consoleSignInPage(email string, slot int, here bool) string {
	e := html.EscapeString(email)
	who, title, goText := "the Claude account this collector reads", "Sign in to the Claude Console", "Open the Console sign-in"
	if email != "" {
		who = `<span class="email">` + e + `</span>`
		title = "Sign in to the Claude Console as " + e
		goText = "Copy the address and open the Console sign-in"
	}
	lead := "claude.ai is signed in here, in this window's other tab, and the collector reads it. What is left of the plan's API credit is only on the Claude Console (platform.claude.com), and the Console has a sign-in of its own."
	if !here {
		lead = "What is left of the plan's API credit is only on the Claude Console (platform.claude.com), and the Console has a sign-in of its own. Another of your machines reads this account on claude.ai; a Console sign-in here is enough."
	}
	codeTo := "the account's email address"
	if email != "" {
		codeTo = e
	}
	google := `<li><strong>Continue with Google</strong>, if the account is a Google one. If Chrome offers no saved password, first sign in to Chrome with the round profile button at the top right of this window.</li>`
	if strings.HasSuffix(strings.ToLower(email), "@privaterelay.appleid.com") {
		codeTo += " (Apple forwards it to your inbox)"
		google = ""
	}
	r := strings.NewReplacer(
		"{{TITLE}}", title,
		"{{SLOT}}", strconv.Itoa(slot),
		"{{WHO}}", who,
		"{{LEAD}}", lead,
		"{{GO}}", goText,
		"{{EMAIL}}", e,
		"{{CODE_TO}}", codeTo,
		"{{GOOGLE}}", google,
		"{{LOGIN}}", html.EscapeString(claudeConsoleLogin()),
	)
	return r.Replace(consoleSignInHTML)
}

const consoleSignInHTML = `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="referrer" content="no-referrer">
<title>{{TITLE}} · tokenmaxr #{{SLOT}}</title>
<style>
  :root { color-scheme: dark; }
  body { margin: 0; background: #14161a; color: #e8e6e1; font: 17px/1.55 system-ui, -apple-system, "Segoe UI", sans-serif; }
  main { max-width: 760px; margin: 0 auto; padding: 44px 32px 56px; }
  .tag { color: #8b9099; font-size: 14px; letter-spacing: .04em; text-transform: uppercase; }
  h1 { font-size: 30px; line-height: 1.3; margin: 10px 0 14px; font-weight: 650; }
  .email { color: #f5b25c; user-select: all; overflow-wrap: anywhere; }
  .lead { margin: 0 0 18px; }
  .go { display: inline-block; margin: 4px 0 18px; padding: 14px 26px; border-radius: 10px; background: #d97757; color: #fff; font-weight: 650; text-decoration: none; font-size: 18px; }
  .go:hover { background: #e2886a; }
  .then { margin: 0 0 30px; padding: 14px 18px; border: 1px solid #f5b25c; border-radius: 10px; background: #221d16; }
  .then p { margin: 0; }
  h2 { font-size: 18px; margin: 26px 0 8px; }
  ol { padding-left: 22px; margin: 0; }
  li { margin: 0 0 12px; }
  strong { color: #fff; }
</style>
</head>
<body>
<main>
  <div class="tag">tokenmaxr · Claude Console sign-in #{{SLOT}}</div>
  <h1>Sign in to the Claude Console as {{WHO}}</h1>
  <p class="lead">{{LEAD}}</p>
  <a class="go" id="go" href="{{LOGIN}}" data-email="{{EMAIL}}">{{GO}}</a>
  <div class="then"><p><strong>Then leave it to the collector.</strong> Once the Console shows its dashboard, the collector reads what is left within a minute, and the account's line shows it, on every machine. Close the window whenever you like.</p></div>
  <h2>This window has no saved passwords</h2>
  <ol>
    <li><strong>Continue with email</strong>: paste the address (the button above copied it). The Console sends a code to {{CODE_TO}}: type the code here. If the email has only a link, paste the link into this window's address bar.</li>
    {{GOOGLE}}
  </ol>
</main>
<script>
  const go = document.getElementById('go');
  go.addEventListener('click', async (ev) => {
    const text = go.dataset.email;
    if (!text) return;
    ev.preventDefault();
    try { await navigator.clipboard.writeText(text); }
    catch {
      const t = document.createElement('textarea'); t.value = text; document.body.appendChild(t); t.select();
      document.execCommand('copy'); t.remove();
    }
    location.href = go.href;
  });
</script>
</body>
</html>
`
