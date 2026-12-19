package studio_oauth

import (
	"html/template"
	"net/http"
	"os"

	"github.com/gin-gonic/gin"

	firebaseapp "github.com/idivarts/backend-sls/pkg/firebase"
)

// The sign-in page the system browser shows. It is served by the backend
// rather than reusing the brand app's screen, because the brand app is an Expo
// Router SPA that owns its own root path — embedding an authorize route in it
// would couple a desktop release to a brand-app release for no gain. This page
// is the authorization server's own surface, which is where it conventionally
// belongs.
//
// The page never sees the authorization code. It signs in with Firebase, hands
// the resulting ID token to /oauth/complete, and follows the redirect the
// backend computes.

func authDomain() string {
	if v := os.Getenv("FIREBASE_AUTH_DOMAIN"); v != "" {
		return v
	}
	// Firebase's own default for a project, so a deploy that sets only the
	// web key still works.
	return firebaseapp.ProjectID + ".firebaseapp.com"
}

func projectID() string { return firebaseapp.ProjectID }

type signInView struct {
	// BasePath is the stage prefix the browser must keep when calling back.
	//
	// A root-relative fetch drops it: served at /dev/oauth/authorize, a
	// fetch("/oauth/complete") resolves to the *prod* stage, which answers 403
	// "Missing Authentication Token" with no error_description — so the page
	// showed its generic fallback and nothing ever reached the dev lambda.
	BasePath  string
	RequestID string
	// DeviceCode is set instead of RequestID when this page is approving a
	// device flow. The page posts whichever one it was given.
	DeviceCode string
	Provider   string
	APIKey     string
	AuthDomain string
	ProjectID  string
}

// Built with html/template, so every value above is escaped in the context it
// lands in — the provider hint is additionally whitelisted upstream.
var signInTmpl = template.Must(template.New("signin").Parse(signInHTML))

func renderSignIn(c *gin.Context, v signInView) {
	// Centrally, not at each call site: a page added later must not be able
	// to forget it and silently post to the wrong stage.
	v.BasePath = StagePathPrefix()

	c.Header("Content-Type", "text/html; charset=utf-8")
	// This page carries a sign-in in flight; a cache anywhere would be a copy
	// of it. Framing is refused for the usual clickjacking reason.
	c.Header("Cache-Control", "no-store, max-age=0")
	c.Header("X-Frame-Options", "DENY")
	c.Header("Referrer-Policy", "no-referrer")
	c.Status(http.StatusOK)
	_ = signInTmpl.Execute(c.Writer, v)
}

var errorTmpl = template.Must(template.New("err").Parse(errorHTML))

func renderError(c *gin.Context, status int, title, detail string) {
	c.Header("Content-Type", "text/html; charset=utf-8")
	c.Header("Cache-Control", "no-store, max-age=0")
	c.Status(status)
	_ = errorTmpl.Execute(c.Writer, map[string]string{"Title": title, "Detail": detail})
}

const brandCSS = `
  :root {
    --navy: #054463; --accent: #02537d; --ink: #16242e;
    --muted: #5b6b76; --line: #e3e8eb; --bg: #f6f8f9;
  }
  * { box-sizing: border-box; }
  body {
    margin: 0; min-height: 100vh; display: grid; place-items: center;
    background: var(--bg); color: var(--ink);
    font: 15px/1.5 -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, sans-serif;
    padding: 24px;
  }
  .card {
    width: 100%; max-width: 380px; background: #fff; border-radius: 16px;
    padding: 36px 32px; box-shadow: 0 1px 2px rgba(5,68,99,.06), 0 12px 32px rgba(5,68,99,.10);
  }
  .mark { width: 44px; height: 44px; border-radius: 12px; background: var(--navy);
          display: grid; place-items: center; margin-bottom: 20px; }
  .mark svg { width: 24px; height: 24px; }
  h1 { font-size: 20px; margin: 0 0 6px; letter-spacing: -.01em; }
  p.sub { margin: 0 0 24px; color: var(--muted); font-size: 14px; }
  button, .btn {
    width: 100%; display: flex; align-items: center; justify-content: center; gap: 10px;
    padding: 12px 16px; border-radius: 10px; border: 1px solid var(--line);
    background: #fff; color: var(--ink); font-size: 15px; font-weight: 500;
    cursor: pointer; margin-bottom: 10px; font-family: inherit;
  }
  button:hover { background: #f4f7f8; }
  button.primary { background: var(--navy); color: #fff; border-color: var(--navy); }
  button.primary:hover { background: var(--accent); }
  button[disabled] { opacity: .55; cursor: default; }
  input {
    width: 100%; padding: 12px 14px; border-radius: 10px; border: 1px solid var(--line);
    font-size: 15px; margin-bottom: 10px; font-family: inherit; background: #fbfcfc;
  }
  input:focus { outline: 2px solid var(--accent); outline-offset: -1px; }
  .divider { display: flex; align-items: center; gap: 12px; margin: 16px 0; color: var(--muted); font-size: 13px; }
  .divider::before, .divider::after { content: ""; flex: 1; height: 1px; background: var(--line); }
  .err { background: #fdeceb; color: #8c2b22; padding: 10px 12px; border-radius: 8px;
         font-size: 13.5px; margin-bottom: 14px; display: none; }
  .err.show { display: block; }
  .done { text-align: center; color: var(--muted); font-size: 14px; }
  a.back { display: inline-block; margin-top: 8px; color: var(--accent); font-size: 13.5px; cursor: pointer; }
`

const markSVG = `<svg viewBox="0 0 24 24" fill="none"><path d="M21.5 3.2 2.8 10.4c-.8.3-.8 1.4 0 1.7l6.3 2.3 2.3 6.3c.3.8 1.4.8 1.7 0L20.8 2.5c.2-.6-.4-1-.9-.8Z" fill="#fff"/></svg>`

const errorHTML = `<!doctype html>
<html lang="en"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>Trendly Studio</title><style>` + brandCSS + `</style></head>
<body><main class="card">
  <div class="mark">` + markSVG + `</div>
  <h1>{{.Title}}</h1>
  <p class="sub">{{.Detail}}</p>
</main></body></html>`

const signInHTML = `<!doctype html>
<html lang="en"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>Sign in to Trendly Studio</title><style>` + brandCSS + `</style></head>
<body>
<main class="card">
  <div class="mark">` + markSVG + `</div>
  <h1>Sign in to Trendly Studio</h1>
  <p class="sub">Use the same Trendly account as the brand app.</p>

  <div class="err" id="err"></div>

  <p class="sub" id="hint-note" style="display:none">One more step — continue below to finish signing in.</p>

  <div id="picker">
    <button id="google" type="button">Continue with Google</button>
    <button id="apple" type="button">Continue with Apple</button>
    <button id="email-toggle" type="button">Continue with Email</button>
  </div>

  <form id="email-form" style="display:none" autocomplete="on">
    <input id="email" type="email" placeholder="Email" autocomplete="username" required>
    <input id="password" type="password" placeholder="Password" autocomplete="current-password" required>
    <button class="primary" id="email-submit" type="submit">Sign in</button>
    <div style="text-align:center"><a class="back" id="back">Use another method</a></div>
  </form>

  <div id="working" style="display:none" class="done">Signing you in…</div>
</main>

<script type="module">
import { initializeApp } from "https://www.gstatic.com/firebasejs/10.14.1/firebase-app.js";
import {
  getAuth, signInWithPopup, signInWithRedirect, getRedirectResult,
  GoogleAuthProvider, OAuthProvider,
  signInWithEmailAndPassword, setPersistence, browserSessionPersistence,
} from "https://www.gstatic.com/firebasejs/10.14.1/firebase-auth.js";

const BASE = {{.BasePath}};
const REQUEST_ID = {{.RequestID}};
const DEVICE_CODE = {{.DeviceCode}};
const HINT = {{.Provider}};

const app = initializeApp({
  apiKey: {{.APIKey}},
  authDomain: {{.AuthDomain}},
  projectId: {{.ProjectID}},
});
const auth = getAuth(app);
// Session persistence, not local: this browser tab exists to hand one session
// to the desktop app. Leaving a signed-in Trendly session in the person's
// browser afterwards is a side effect they did not ask for.
await setPersistence(auth, browserSessionPersistence);

const el = (id) => document.getElementById(id);
const showErr = (msg) => {
  el("err").textContent = msg;
  el("err").classList.add("show");
  el("working").style.display = "none";
  el("picker").style.display = "";
};
const working = () => {
  el("err").classList.remove("show");
  el("picker").style.display = "none";
  el("email-form").style.display = "none";
  el("working").style.display = "";
};

// Firebase's codes are not sentences. These are the ones a person actually
// hits; anything else falls through to the raw message.
const FRIENDLY = {
  "auth/invalid-credential": "That email and password do not match an account.",
  "auth/wrong-password": "That email and password do not match an account.",
  "auth/user-not-found": "There is no Trendly account with that email.",
  "auth/too-many-requests": "Too many attempts. Wait a moment and try again.",
  "auth/popup-closed-by-user": "The sign-in window closed before it finished.",
  "auth/popup-blocked": "Your browser blocked the sign-in window. Allow pop-ups and try again.",
  "auth/unauthorized-domain": "This Trendly deployment is not authorised for sign-in yet.",
};

async function finish(user) {
  working();
  const idToken = await user.getIdToken();
  const res = await fetch(BASE + "/oauth/complete", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ request_id: REQUEST_ID, device_code: DEVICE_CODE, id_token: idToken }),
  });
  const body = await res.json().catch(() => ({}));
  if (!res.ok || !body.redirect_to) {
    // Sign out again: a failed handoff should not leave a session behind.
    await auth.signOut().catch(() => {});
    showErr(body.error_description || "Could not complete sign-in. Please try again.");
    return;
  }
  el("working").textContent = DEVICE_CODE
    ? "Signed in. You can close this tab."
    : "Signed in. Returning to Trendly Studio…";
  window.location.replace(body.redirect_to);
}

function providerFor(name) {
  const provider = name === "google" ? new GoogleAuthProvider() : new OAuthProvider("apple.com");
  if (name === "google") provider.setCustomParameters({ prompt: "select_account" });
  return provider;
}

// Always a popup, always from a click.
//
// The hint used to start a redirect automatically, because a popup with no
// user gesture behind it is blocked. That redirect cannot work here: this page
// is on be.trendly.now and the Firebase authDomain is
// trendly-9ab99.firebaseapp.com, and since Chrome partitioned third-party
// storage, getRedirectResult on a cross-domain return comes back empty. The
// log showed it exactly — sign in at Google, land back here, "that sign-in did
// not complete", then click the button and the popup completes in one go.
//
// So the hint no longer fires anything. It leads the eye to one button and the
// person clicks it, which is the gesture the popup needs. One click, and it
// works, rather than no click and it does not.
async function social(providerName) {
  try {
    working();
    const cred = await signInWithPopup(auth, providerFor(providerName));
    await finish(cred.user);
  } catch (e) {
    if (e?.code === "auth/popup-blocked") {
      // Last resort. It may still fail on the way back for the reason above,
      // and the message below says what to do when it does.
      sessionStorage.setItem("hf-redirecting", "1");
      await signInWithRedirect(auth, providerFor(providerName));
      return;
    }
    showErr(FRIENDLY[e?.code] || e?.message || "Sign-in failed.");
  }
}

// Coming back from the blocked-popup fallback above. Read once, into a
// constant: the handler below consumes the flag, and an auto-start that
// re-read it found it gone and redirected afresh — an endless loop, seen as
// identical /oauth/authorize hits 8 seconds apart.
const RETURNING = !!sessionStorage.getItem("hf-redirecting");

try {
  if (RETURNING) {
    sessionStorage.removeItem("hf-redirecting");
    working();
    const result = await getRedirectResult(auth);
    if (result?.user) {
      await finish(result.user);
    } else {
      // Not "try again": trying the same way again fails the same way. The
      // button below uses a popup, which does work from this domain.
      showErr("That sign-in did not finish. Allow pop-ups for this site, then use a button below.");
    }
  }
} catch (e) {
  showErr(FRIENDLY[e?.code] || e?.message || "Sign-in failed.");
}

el("google").addEventListener("click", () => social("google"));
el("apple").addEventListener("click", () => social("apple"));
el("email-toggle").addEventListener("click", () => {
  el("picker").style.display = "none";
  el("email-form").style.display = "";
  el("email").focus();
});
el("back").addEventListener("click", () => {
  el("email-form").style.display = "none";
  el("picker").style.display = "";
});
el("email-form").addEventListener("submit", async (ev) => {
  ev.preventDefault();
  try {
    working();
    const cred = await signInWithEmailAndPassword(auth, el("email").value, el("password").value);
    await finish(cred.user);
  } catch (e) {
    el("email-form").style.display = "";
    showErr(FRIENDLY[e?.code] || e?.message || "Sign-in failed.");
  }
});

// The desktop app says which button the person pressed, so the browser opens
// straight into that provider rather than asking twice. No gesture here, so
// this goes by redirect rather than popup.
// The hint leads, it does not act. Opening the email form needs no gesture,
// so that one still happens by itself; a provider button is moved to the top
// and made primary, and waits for the click that lets its popup open.
if (!RETURNING) {
  if (HINT === "email") {
    el("email-toggle").click();
  } else if (HINT === "google" || HINT === "apple") {
    const button = el(HINT);
    button.classList.add("primary");
    el("picker").prepend(button);
    el("hint-note").style.display = "";
    button.focus();
  }
}
</script>
</body></html>`
