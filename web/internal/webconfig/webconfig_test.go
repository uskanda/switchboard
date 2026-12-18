package webconfig

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "web.yaml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoad(t *testing.T) {
	cfg, err := Load(write(t, "listen: 192.168.0.82:8783\nsocket: /tmp/inbox.sock\n"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Listen != "192.168.0.82:8783" || cfg.Socket != "/tmp/inbox.sock" {
		t.Fatalf("cfg = %+v", cfg)
	}
	for _, ok := range []string{"127.0.0.1:8783", "[fd00::5]:8783", "10.0.0.2:8783", "172.16.1.1:8783", "[::1]:8783", "169.254.1.1:8783", "[fe80::1]:8783", "[::ffff:192.168.0.82]:8783"} {
		if _, err := Load(write(t, "listen: \""+ok+"\"\n")); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
}

func TestLoadRejectsAnUnsafeListen(t *testing.T) {
	for name, c := range map[string]struct{ body, want string }{
		"missing":     {"socket: /tmp/x\n", "listen is required"},
		"empty host":  {"listen: \":8783\"\n", "IP address"},
		"all ipv4":    {"listen: 0.0.0.0:8783\n", "every interface"},
		"all ipv6":    {"listen: \"[::]:8783\"\n", "every interface"},
		"all mapped":  {"listen: \"[::ffff:0.0.0.0]:8783\"\n", "every interface"},
		"global v4":   {"listen: 8.8.8.8:8783\n", "not a loopback, private"},
		"global v6":   {"listen: \"[2001:db8::1]:8783\"\n", "not a loopback, private"},
		"cgnat":       {"listen: 100.100.1.2:8783\n", "not a loopback, private"},
		"host name":   {"listen: box.local:8783\n", "IP address"},
		"no port":     {"listen: 192.168.0.82\n", "listen"},
		"unknown key": {"listen: 192.168.0.82:8783\ntoken: x\n", "token"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Load(write(t, c.body))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want %q", err, c.want)
			}
		})
	}
}

func TestDefaultPath(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "/cfg")
	if got := DefaultPath(); got != "/cfg/switchboard/web.yaml" {
		t.Fatalf("DefaultPath = %q", got)
	}
}

func TestOriginIsTheListenAddressByDefault(t *testing.T) {
	cfg, err := Load(write(t, "listen: 192.168.0.82:8783\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Origin(); got != "http://192.168.0.82:8783" {
		t.Fatalf("Origin = %q", got)
	}
	if cfg.TLS.On() {
		t.Fatal("TLS is on without tls")
	}
}

func TestTLSMakesTheOriginHTTPS(t *testing.T) {
	cfg, err := Load(write(t, "listen: 192.168.0.82:8783\ntls:\n  cert: /etc/sb/cert.pem\n  key: /etc/sb/key.pem\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Origin(); got != "https://192.168.0.82:8783" || !cfg.TLS.On() {
		t.Fatalf("Origin = %q, TLS = %+v", got, cfg.TLS)
	}
}

func TestPublicURLIsTheOrigin(t *testing.T) {
	for body, want := range map[string]string{
		"listen: 127.0.0.1:8783\npublic_url: https://inbox.example.test\n":                                                "https://inbox.example.test",
		"listen: 127.0.0.1:8783\npublic_url: https://inbox.example.test/\n":                                               "https://inbox.example.test",
		"listen: 127.0.0.1:8783\npublic_url: http://box.local:8783\n":                                                     "http://box.local:8783",
		"listen: 192.168.0.82:8783\npublic_url: https://inbox.example.test:8783\ntls:\n  cert: /c.pem\n  key: /k.pem\n": "https://inbox.example.test:8783",
	} {
		cfg, err := Load(write(t, body))
		if err != nil {
			t.Errorf("%q: %v", body, err)
			continue
		}
		if got := cfg.Origin(); got != want {
			t.Errorf("%q: Origin = %q, want %q", body, got, want)
		}
	}
}

func TestLoadRejectsABadTLSOrPublicURL(t *testing.T) {
	for name, c := range map[string]struct{ body, want string }{
		"cert only":         {"listen: 127.0.0.1:8783\ntls:\n  cert: /c.pem\n", "both"},
		"key only":          {"listen: 127.0.0.1:8783\ntls:\n  key: /k.pem\n", "both"},
		"relative cert":     {"listen: 127.0.0.1:8783\ntls:\n  cert: c.pem\n  key: /k.pem\n", "absolute"},
		"other scheme":      {"listen: 127.0.0.1:8783\npublic_url: ftp://inbox.example.test\n", "http:// or https://"},
		"no scheme":         {"listen: 127.0.0.1:8783\npublic_url: inbox.example.test\n", "http:// or https://"},
		"with a path":       {"listen: 127.0.0.1:8783\npublic_url: https://inbox.example.test/inbox\n", "path"},
		"with a query":      {"listen: 127.0.0.1:8783\npublic_url: https://inbox.example.test/?a=1\n", "path"},
		"with a user":       {"listen: 127.0.0.1:8783\npublic_url: https://me@inbox.example.test\n", "user"},
		"default https":     {"listen: 127.0.0.1:8783\npublic_url: https://inbox.example.test:443\n", "default port"},
		"default http":      {"listen: 127.0.0.1:8783\npublic_url: http://inbox.example.test:80\n", "default port"},
		"http over tls":     {"listen: 127.0.0.1:8783\npublic_url: http://inbox.example.test\ntls:\n  cert: /c.pem\n  key: /k.pem\n", "https://"},
		"unknown tls field": {"listen: 127.0.0.1:8783\ntls:\n  cert: /c.pem\n  key: /k.pem\n  ca: /x\n", "ca"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Load(write(t, c.body))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want %q", err, c.want)
			}
		})
	}
}
