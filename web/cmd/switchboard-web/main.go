// Command switchboard-web serves the web inbox: the waiting issues and a reply box, in a browser on the LAN. It asks
// the core's inbox service (switchboard inbox serve) for everything and holds no forge token.
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/uskanda/switchboard/inboxapi"
	"github.com/uskanda/switchboard/web/internal/assets"
	"github.com/uskanda/switchboard/web/internal/server"
	"github.com/uskanda/switchboard/web/internal/webconfig"
)

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

const usage = "usage: switchboard-web serve [--config FILE]"

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] != "serve" {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	fs := flag.NewFlagSet("switchboard-web serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	path := fs.String("config", webconfig.DefaultPath(), "web configuration file")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	cfg, err := webconfig.Load(*path)
	if err != nil {
		fmt.Fprintf(stderr, "switchboard-web: %v\n", err)
		return 1
	}
	// The certificate is read here, once, before the port opens: after a renewal the service is restarted.
	var certs *tls.Config
	if cfg.TLS.On() {
		pair, err := tls.LoadX509KeyPair(cfg.TLS.Cert, cfg.TLS.Key)
		if err != nil {
			fmt.Fprintf(stderr, "switchboard-web: tls: %v\n", err)
			return 1
		}
		certs = &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS12}
	}
	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		fmt.Fprintf(stderr, "switchboard-web: %v\n", err)
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	srv := &http.Server{
		Handler:           &server.Server{Inbox: &inboxapi.Client{Socket: cfg.Socket}, Listen: cfg.Listen, Origin: cfg.Origin(), Assets: assets.FS()},
		TLSConfig:         certs,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
	}
	// Serve returns as soon as Shutdown begins; the requests still open are waited for through shutDown.
	shutDown := make(chan struct{})
	go func() {
		defer close(shutDown)
		<-ctx.Done()
		shut, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		srv.Shutdown(shut)
	}()
	sock := cfg.Socket
	if sock == "" {
		// The client looks the socket up on each request: the inbox service may not have made it yet.
		sock = inboxapi.DefaultSocket() + " (looked up on each request)"
	}
	fmt.Fprintf(stderr, "switchboard-web: serving %s on %s, inbox service at %s\n", cfg.Origin(), cfg.Listen, sock)
	serve := func() error { return srv.Serve(ln) }
	if certs != nil {
		serve = func() error { return srv.ServeTLS(ln, "", "") }
	}
	if err := serve(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		fmt.Fprintf(stderr, "switchboard-web: %v\n", err)
		return 1
	}
	<-shutDown
	return 0
}
