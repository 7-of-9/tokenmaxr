package accountusage

// The page a sign-in window opens on: which account to sign in as, why the
// window is a profile of its own (so it holds no saved passwords), and two
// ways in without one. It is a file in the profile, written for each window;
// its one link goes to the Claude sign-in page.

import (
	"html"
	"strconv"
	"strings"
)

const signInPageFile = "tokenmaxr-sign-in.html"

// signInPage is the page for sign-in number slot, for the account email
// ("" when the owner has not said which).
func signInPage(email string, slot int, passkeys passkeyNote) string {
	e := html.EscapeString(email)
	who, title := `the Claude account this collector should watch`, "Sign in to Claude"
	if email != "" {
		who = `<span class="email" id="email">` + e + `</span> <button type="button" id="copy" data-email="` + e + `">Copy</button>`
		title = "Sign in to Claude as " + e
	}
	codeTo := "that account's email address"
	if email != "" {
		codeTo = e
	}
	r := strings.NewReplacer(
		"{{TITLE}}", title,
		"{{PASSKEYS}}", passkeyHTML(passkeys, strconv.Itoa(slot)),
		"{{SLOT}}", strconv.Itoa(slot),
		"{{WHO}}", who,
		"{{CODE_TO}}", codeTo,
		"{{LOGIN}}", html.EscapeString(claudeWebBase+"/login"),
	)
	return r.Replace(signInHTML)
}

const signInHTML = `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="referrer" content="no-referrer">
<title>{{TITLE}} · tokenmaxr sign-in #{{SLOT}}</title>
<style>
  :root { color-scheme: dark; }
  body { margin: 0; background: #14161a; color: #e8e6e1; font: 17px/1.55 system-ui, -apple-system, "Segoe UI", sans-serif; }
  main { max-width: 760px; margin: 0 auto; padding: 44px 32px 56px; }
  .tag { color: #8b9099; font-size: 14px; letter-spacing: .04em; text-transform: uppercase; }
  h1 { font-size: 30px; line-height: 1.3; margin: 10px 0 18px; font-weight: 650; }
  .email { color: #f5b25c; user-select: all; overflow-wrap: anywhere; }
  #copy { font: inherit; font-size: 14px; vertical-align: middle; margin-left: 6px; padding: 4px 12px; border-radius: 6px; border: 1px solid #3a3f47; background: #1f232a; color: #e8e6e1; cursor: pointer; }
  #copy:hover { border-color: #f5b25c; }
  .go { display: inline-block; margin: 8px 0 18px; padding: 14px 26px; border-radius: 10px; background: #d97757; color: #fff; font-weight: 650; text-decoration: none; font-size: 18px; }
  .then { margin: 0 0 30px; padding: 14px 18px; border: 1px solid #f5b25c; border-radius: 10px; background: #221d16; }
  .then p { margin: 0; }
  .go:hover { background: #e2886a; }
  h2 { font-size: 18px; margin: 26px 0 8px; }
  ol { padding-left: 22px; margin: 0; }
  li { margin: 0 0 12px; }
  strong { color: #fff; }
  .note { color: #a5aab3; font-size: 15px; border-top: 1px solid #2a2e35; margin-top: 30px; padding-top: 18px; }
  .small { color: #a5aab3; font-size: 15px; }
  code { font: 14px ui-monospace, Consolas, monospace; background: #1f232a; border: 1px solid #2a2e35; border-radius: 5px; padding: 2px 6px; user-select: all; white-space: nowrap; }
</style>
</head>
<body>
<main>
  <div class="tag">tokenmaxr · Claude sign-in #{{SLOT}}</div>
  <h1>Sign in to Claude as {{WHO}}</h1>
  <a class="go" href="{{LOGIN}}" target="_blank" rel="noreferrer">Open the Claude sign-in page</a>
  <div class="then"><p><strong>Then close this whole window</strong>, with all its tabs, once claude.ai shows your chats. The collector reads the account only after this window is closed, within a minute; until then the dashboard says the sign-in window is open.</p></div>
  <h2>This window has no saved passwords</h2>
  <p>It is a Chrome profile of the collector's own, kept apart from your everyday Chrome, which no program may read out of sight. Two ways in without a saved password:</p>
  <ol>
    <li><strong>Continue with email.</strong> Claude sends a sign-in code to {{CODE_TO}}: type the code here. If the email has only a link, copy the link and paste it into this window's address bar: opened in your everyday browser, it would sign that browser in instead.</li>
    <li><strong>Continue with Google.</strong> If Chrome offers no saved password, first sign in to Chrome with the round profile button at the top right of this window: your saved passwords come with it.</li>
  </ol>{{PASSKEYS}}
  <h2>After that</h2>
  <p>The collector reads this account's limit resets about once an hour, with no window. It clicks nothing and never uses a reset.</p>
  <p class="note">You sign in once. If Claude signs this window out, the dashboard shows "sign in again" on the account, and its button opens this page again.</p>
</main>
<script>
  const b = document.getElementById('copy');
  if (b) b.addEventListener('click', async () => {
    const text = b.dataset.email;
    try { await navigator.clipboard.writeText(text); }
    catch {
      const r = document.createRange(); r.selectNodeContents(document.getElementById('email'));
      const s = getSelection(); s.removeAllRanges(); s.addRange(r); document.execCommand('copy');
    }
    b.textContent = 'Copied';
    setTimeout(() => { b.textContent = 'Copy'; }, 1500);
  });
</script>
</body>
</html>
`
