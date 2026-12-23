package server

import (
	"net/http"
	"testing"

	"github.com/uskanda/switchboard/inboxapi"
)

// publicOrigin is a web inbox reached by a name over HTTPS: web.yaml's public_url, or tls with listen (issue #155).
const publicOrigin = "https://inbox.example.test"

func publicServer(f *fakeInbox) *Server {
	return &Server{Inbox: f, Listen: listen, Origin: publicOrigin, Assets: assets}
}

var publicGood = map[string]string{"Content-Type": "application/json", "Origin": publicOrigin, "Host": "inbox.example.test"}

func TestAPublicOriginIsTheOnlyAddressAnswered(t *testing.T) {
	f := &fakeInbox{}
	if w := do(publicServer(f), "GET", "/api/inbox", "", map[string]string{"Host": "inbox.example.test"}); w.Code != http.StatusOK {
		t.Fatalf("by the public name: %d %s", w.Code, w.Body)
	}
	// The listen address is no longer a name of the inbox: a page that reaches it another way is not answered.
	for _, host := range []string{listen, "evil.example", "inbox.example.test:8783"} {
		if w := do(publicServer(f), "GET", "/api/inbox", "", map[string]string{"Host": host}); w.Code != http.StatusMisdirectedRequest {
			t.Errorf("Host %s: %d", host, w.Code)
		}
	}
}

func TestAReplyIsTakenOnlyFromThePublicOrigin(t *testing.T) {
	f := &fakeInbox{}
	if w := do(publicServer(f), "POST", "/api/reply", `{"ref":"gh:o/r#12","text":"x"}`, publicGood); w.Code != http.StatusNoContent {
		t.Fatalf("from the public origin: %d %s", w.Code, w.Body)
	}
	for name, h := range map[string]map[string]string{
		"http of the same name": {"Content-Type": "application/json", "Origin": "http://inbox.example.test", "Host": "inbox.example.test"},
		"the listen address":    {"Content-Type": "application/json", "Origin": "http://" + listen, "Host": "inbox.example.test"},
		"another site":          {"Content-Type": "application/json", "Origin": "https://evil.example", "Host": "inbox.example.test"},
		"no origin":             {"Content-Type": "application/json", "Host": "inbox.example.test"},
	} {
		t.Run(name, func(t *testing.T) {
			g := &fakeInbox{}
			if w := do(publicServer(g), "POST", "/api/reply", `{"ref":"gh:o/r#12","text":"x"}`, h); w.Code != http.StatusForbidden {
				t.Fatalf("status = %d", w.Code)
			}
			if len(g.replies) != 0 {
				t.Fatal("the reply was passed on")
			}
		})
	}
	if len(f.replies) != 1 {
		t.Fatalf("replies = %+v", f.replies)
	}
}

func TestTheLoginComesBackToThePublicOrigin(t *testing.T) {
	f := &fakeInbox{auth: &fakeAuth{}}
	s := publicServer(f)
	do(s, "GET", "/auth/login", "", map[string]string{"Host": "inbox.example.test"})
	do(s, "GET", "/auth/callback?state=st&code=alice", "", map[string]string{"Host": "inbox.example.test"})
	want := publicOrigin + "/auth/callback"
	if len(f.auth.started) != 1 || f.auth.started[0] != want {
		t.Errorf("start redirect = %v, want %s", f.auth.started, want)
	}
	if len(f.auth.callbacks) != 1 || f.auth.callbacks[0] != (inboxapi.AuthCallbackRequest{State: "st", Code: "alice", Redirect: want}) {
		t.Errorf("callback = %+v", f.auth.callbacks)
	}
}

func TestCookiesAreSecureOverHTTPSOnly(t *testing.T) {
	for origin, secure := range map[string]bool{publicOrigin: true, "": false, "http://box.local:8783": false} {
		host := listen
		if origin != "" {
			host = origin[len("https://"):]
			if !secure {
				host = origin[len("http://"):]
			}
		}
		h := map[string]string{"Host": host}
		f := &fakeInbox{auth: &fakeAuth{}}
		s := &Server{Inbox: f, Listen: listen, Origin: origin, Assets: assets}
		for _, c := range do(s, "GET", "/auth/login?next=/issue/1", "", h).Result().Cookies() {
			if c.Secure != secure {
				t.Errorf("origin %q: login cookie %s Secure = %v", origin, c.Name, c.Secure)
			}
		}
		cookies := do(s, "GET", "/auth/callback?state=st&code=alice", "", h).Result().Cookies()
		if len(cookies) == 0 {
			t.Fatalf("origin %q: no session cookie", origin)
		}
		for _, c := range cookies {
			if c.Secure != secure {
				t.Errorf("origin %q: callback cookie %s Secure = %v", origin, c.Name, c.Secure)
			}
		}
		post := map[string]string{"Content-Type": "application/json", "Host": host, "Origin": s.origin(), "Cookie": CookieName + "=sid-alice"}
		for _, c := range do(s, "POST", "/api/logout", "{}", post).Result().Cookies() {
			if c.Secure != secure {
				t.Errorf("origin %q: logout cookie %s Secure = %v", origin, c.Name, c.Secure)
			}
		}
	}
}

func TestHTTPSTellsTheBrowserToStayOnHTTPS(t *testing.T) {
	if got := do(publicServer(&fakeInbox{}), "GET", "/", "", map[string]string{"Host": "inbox.example.test"}).Header().Get("Strict-Transport-Security"); got == "" {
		t.Error("no Strict-Transport-Security over https")
	}
	if got := do(newServer(&fakeInbox{}), "GET", "/", "", nil).Header().Get("Strict-Transport-Security"); got != "" {
		t.Errorf("Strict-Transport-Security over http: %q", got)
	}
}
