// Package webconfig reads web.yaml, the settings of the web inbox. They are kept apart from the core's
// config.yaml, which knows nothing of the web inbox.
package webconfig

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// Config is web.yaml.
type Config struct {
	// Listen is the address to serve on: an IP address of this host and a port. There is no default, and every
	// interface (0.0.0.0, ::) is refused: which network sees the inbox is for the user to decide.
	Listen string `yaml:"listen"`
	// Socket is the inbox service's socket; inboxapi.DefaultSocket, looked up on each request, when empty.
	Socket string `yaml:"socket"`
	// TLS makes the web inbox serve HTTPS itself (issue #155). Without it, it serves plain HTTP.
	TLS TLS `yaml:"tls"`
	// PublicURL is the one address browsers open the inbox at, when that is not the listen address: a name, or the
	// address of a reverse proxy that ends TLS in front of a loopback listen. The Host and Origin checks, the
	// login's way back and the cookies' Secure follow it. Empty means the listen address, over HTTPS with tls.
	PublicURL string `yaml:"public_url"`
}

// TLS is the certificate web.yaml's tls names. Both files are read at start; the key stays where the user put it.
type TLS struct {
	Cert string `yaml:"cert"`
	Key  string `yaml:"key"`
}

// On tells whether the web inbox serves HTTPS itself.
func (t TLS) On() bool { return t.Cert != "" }

// Origin is the scheme, host and port browsers reach the inbox at, as a browser writes it in the Origin header.
func (c *Config) Origin() string {
	if c.PublicURL != "" {
		return strings.TrimSuffix(c.PublicURL, "/")
	}
	if c.TLS.On() {
		return "https://" + c.Listen
	}
	return "http://" + c.Listen
}

// DefaultPath is $XDG_CONFIG_HOME/switchboard/web.yaml, with ~/.config when XDG_CONFIG_HOME is unset.
func DefaultPath() string {
	base := os.Getenv("XDG_CONFIG_HOME")
	if base == "" {
		base = filepath.Join(os.Getenv("HOME"), ".config")
	}
	return filepath.Join(base, "switchboard", "web.yaml")
}

// Load reads and checks web.yaml at path.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read the web configuration: %w", err)
	}
	var c Config
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if err := c.check(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &c, nil
}

func (c *Config) check() error {
	if c.Listen == "" {
		return errors.New("listen is required: write the LAN address of this host and a port, such as 192.168.0.82:8783")
	}
	host, port, err := net.SplitHostPort(c.Listen)
	if err != nil || port == "" {
		return fmt.Errorf("listen must be an IP address and a port, got %q", c.Listen)
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return fmt.Errorf("listen must name an IP address, not %q: the Host check compares against this one value", host)
	}
	// An IPv4-mapped address ([::ffff:0.0.0.0]) is checked as the IPv4 address it maps.
	ip = ip.Unmap()
	if ip.IsUnspecified() {
		return fmt.Errorf("listen %q would serve on every interface; write the LAN address of this host instead", c.Listen)
	}
	// ADR-036: the inbox has no authentication, so it is served only where the internet cannot reach it directly.
	if !ip.IsLoopback() && !ip.IsPrivate() && !ip.IsLinkLocalUnicast() {
		return fmt.Errorf("listen %q is not a loopback, private (10/8, 172.16/12, 192.168/16, fc00::/7) or link-local address; write the LAN address of this host instead", c.Listen)
	}
	if err := c.TLS.check(); err != nil {
		return err
	}
	return c.checkPublicURL()
}

func (t TLS) check() error {
	if (t.Cert == "") != (t.Key == "") {
		return errors.New("tls needs both cert and key")
	}
	for _, p := range []string{t.Cert, t.Key} {
		if p != "" && !filepath.IsAbs(p) {
			return fmt.Errorf("tls: %q must be an absolute path", p)
		}
	}
	return nil
}

// checkPublicURL keeps public_url to what a browser sends as an Origin, so the checks stay one string comparison.
func (c *Config) checkPublicURL() error {
	if c.PublicURL == "" {
		return nil
	}
	u, err := url.Parse(c.PublicURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return fmt.Errorf("public_url must start with http:// or https:// and name a host, got %q", c.PublicURL)
	}
	if u.User != nil {
		return fmt.Errorf("public_url %q must not hold a user", c.PublicURL)
	}
	if (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("public_url %q must not hold a path, a query or a fragment: the inbox is served at the root", c.PublicURL)
	}
	if (u.Scheme == "https" && u.Port() == "443") || (u.Scheme == "http" && u.Port() == "80") {
		return fmt.Errorf("public_url %q names the default port, which a browser leaves out of Host and Origin; write it without the port", c.PublicURL)
	}
	if c.TLS.On() && u.Scheme != "https" {
		return fmt.Errorf("public_url %q must start with https:// when tls is set", c.PublicURL)
	}
	return nil
}
