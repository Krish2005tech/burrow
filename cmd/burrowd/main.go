// Command burrowd is the public side of burrow.
package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/krish2005tech/burrow/internal/server"
	"github.com/krish2005tech/burrow/internal/tlscert"
	"github.com/krish2005tech/burrow/internal/token"
)

// version is set by the linker in release builds.
var version = "dev"

const usage = `burrowd is the public side of burrow.

Usage:
  burrowd [flags]                      run the server
  burrowd token create [--name NAME]   print the owner's token, once
          [--replace]                  and cancel the previous one
  burrowd token list                   list tokens by ID
  burrowd token revoke ID              delete a token
  burrowd version

Every flag can also be set in the environment: --data-dir is BURROWD_DATA_DIR.

Flags:
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// A second signal should kill the process if draining takes too long.
	context.AfterFunc(ctx, stop)

	args := os.Args[1:]
	command := ""
	if len(args) > 0 {
		command = args[0]
	}
	var err error
	switch command {
	case "token":
		err = runToken(args[1:])
	case "version", "--version":
		fmt.Println("burrowd", version)
	default:
		err = runServer(ctx, args)
	}
	if err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, "burrowd:", err)
		os.Exit(1)
	}
}

func runServer(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("burrowd", flag.ContinueOnError)
	fs.Usage = func() {
		fmt.Fprint(fs.Output(), usage)
		fs.PrintDefaults()
	}
	dev := fs.Bool("dev", false, "serve plain HTTP on localhost")
	domain := fs.String("domain", "", "parent `domain` of all tunnels, e.g. example.com")
	singleHost := fs.String("single-host", "", "serve one tunnel at a time at this public `host`, behind a reverse proxy that handles HTTPS")
	addr := fs.String("addr", "", "listen `address` (default :443, 127.0.0.1:8080 with --dev, or 127.0.0.1:8005 with --single-host)")
	httpAddr := fs.String("http-addr", ":80", "`address` that redirects HTTP to HTTPS; empty disables it")
	dnsProvider := fs.String("dns-provider", "cloudflare", "DNS `provider` for certificates: "+tlscert.Providers())
	acmeEmail := fs.String("acme-email", "", "contact `email` given to the certificate authority")
	acmeCA := fs.String("acme-ca", "", "ACME directory `url` (default Let's Encrypt)")
	dataDir := dataDirFlag(fs)
	maxTunnels := fs.Int("max-tunnels-per-token", 5, "open tunnels allowed per token")
	maxStreams := fs.Int("max-streams-per-tunnel", 200, "concurrent requests allowed per tunnel")
	maxHeader := fs.Int("max-header-bytes", 64<<10, "largest accepted request header")
	headerTimeout := fs.Duration("header-timeout", 10*time.Second, "time allowed to send request headers")
	grace := fs.Duration("shutdown-grace", 10*time.Second, "time in-flight requests get on shutdown")
	verbose := fs.Bool("verbose", false, "log debug messages")
	if err := parse(fs, args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	*singleHost = strings.ToLower(*singleHost)
	switch {
	case *singleHost != "":
		if *dev || *domain != "" {
			return errors.New("--single-host cannot be combined with --dev or --domain")
		}
		// localhost is for trying this mode without a proxy.
		if *singleHost != "localhost" && !validDomain.MatchString(*singleHost) {
			return fmt.Errorf("--single-host must be a host name such as tunnel.example.com, got %q", *singleHost)
		}
		*addr = cmp.Or(*addr, "127.0.0.1:8005")
	case *dev:
		*domain = cmp.Or(*domain, "localhost")
		*addr = cmp.Or(*addr, "127.0.0.1:8080")
	default:
		*addr = cmp.Or(*addr, ":443")
		*domain = strings.ToLower(*domain)
		if !validDomain.MatchString(*domain) {
			return fmt.Errorf("--domain must be a domain name such as example.com, got %q", *domain)
		}
	}

	level := slog.LevelInfo
	if *verbose {
		level = slog.LevelDebug
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
	tokens := tokenStore(*dataDir)
	if recs, err := tokens.List(); err != nil {
		return fmt.Errorf("reading tokens: %w", err)
	} else if len(recs) == 0 {
		log.Warn("no tokens exist yet, so no client can connect; run: burrowd token create", "data_dir", *dataDir)
	}
	cfg := server.Config{
		Domain:              *domain,
		Dev:                 *dev,
		SingleHost:          *singleHost,
		Tokens:              tokens,
		MaxTunnelsPerToken:  *maxTunnels,
		MaxStreamsPerTunnel: *maxStreams,
		MaxHeaderBytes:      *maxHeader,
		HeaderTimeout:       *headerTimeout,
		ShutdownGrace:       *grace,
		Logger:              log,
	}
	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		return err
	}
	defer ln.Close()
	if *singleHost != "" {
		if a, ok := ln.Addr().(*net.TCPAddr); ok && !a.IP.IsLoopback() {
			log.Warn("listening beyond localhost: tokens travel unencrypted and visitor addresses can be forged unless only the proxy can connect", "addr", a.String())
		}
	} else if !*dev {
		tlsConfig, stop, err := tlscert.Manage(ctx, tlscert.Options{
			Domain:     *domain,
			Email:      *acmeEmail,
			CA:         *acmeCA,
			Provider:   *dnsProvider,
			StorageDir: filepath.Join(*dataDir, "certificates"),
		})
		if err != nil {
			return err
		}
		defer stop()
		cfg.TLSConfig = tlsConfig

		if *httpAddr != "" {
			_, port, _ := net.SplitHostPort(ln.Addr().String())
			stop, err := startRedirect(*httpAddr, server.RedirectHTTPS(*domain, port), log)
			if err != nil {
				return err
			}
			defer stop()
		}
	}
	log.Info("listening", "version", version, "addr", ln.Addr().String(), "domain", cmp.Or(cfg.SingleHost, cfg.Domain))
	return server.New(cfg).Serve(ctx, ln)
}

var validDomain = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]*[a-z0-9])?\.)+[a-z0-9-]*[a-z][a-z0-9-]*$`)

func startRedirect(addr string, h http.Handler, log *slog.Logger) (stop func(), err error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("HTTP redirect: %w", err)
	}
	// Redirects take no time and carry no streams, so full timeouts are safe.
	srv := &http.Server{
		Handler:        h,
		ReadTimeout:    5 * time.Second,
		WriteTimeout:   5 * time.Second,
		MaxHeaderBytes: 16 << 10,
		ErrorLog:       slog.NewLogLogger(log.Handler(), slog.LevelDebug),
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
			log.Error("HTTP redirect stopped", "err", err)
		}
	}()
	return func() { _ = srv.Close(); <-done }, nil
}

func runToken(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: burrowd token create|list|revoke")
	}
	fs := flag.NewFlagSet("burrowd token "+args[0], flag.ContinueOnError)
	dataDir := dataDirFlag(fs)
	switch args[0] {
	case "create":
		name := fs.String("name", "", "a `label` to recognise the token by")
		replace := fs.Bool("replace", false, "cancel the existing owner token")
		if err := parse(fs, args[1:]); err != nil {
			return err
		}
		tok, rec, err := createOwner(tokenStore(*dataDir), *name, *replace)
		if err != nil {
			return err
		}
		// Only the token goes to stdout, so it can be piped.
		fmt.Fprintf(os.Stderr, "Created token %s in %s. It will not be shown again:\n", rec.ID, *dataDir)
		fmt.Println(tok)
		return nil
	case "list":
		if err := parse(fs, args[1:]); err != nil {
			return err
		}
		recs, err := tokenStore(*dataDir).List()
		if err != nil {
			return err
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tCREATED\tEXPIRES\tNAME")
		for _, r := range recs {
			expires := "never"
			if !r.Expires.IsZero() {
				expires = r.Expires.Format(time.DateTime)
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", r.ID, r.Created.Format(time.DateTime), expires, r.Name)
		}
		return tw.Flush()
	case "revoke":
		if err := parse(fs, args[1:]); err != nil {
			return err
		}
		if fs.NArg() != 1 {
			return errors.New("usage: burrowd token revoke [--data-dir DIR] ID")
		}
		if err := tokenStore(*dataDir).Revoke(fs.Arg(0)); err != nil {
			return err
		}
		fmt.Println("Revoked. Tunnels already open with this token last until they disconnect.")
		return nil
	default:
		return fmt.Errorf("unknown command: token %s", args[0])
	}
}

// createOwner keeps the server to a single owner token. Guest tokens do not
// count: the owner makes those from the client.
func createOwner(store *token.Store, name string, replace bool) (string, token.Record, error) {
	recs, err := store.List()
	if err != nil {
		return "", token.Record{}, err
	}
	recs = slices.DeleteFunc(recs, func(r token.Record) bool { return r.Guest })
	if len(recs) > 0 && !replace {
		return "", token.Record{}, fmt.Errorf("an owner token already exists (%s %s); pass --replace to cancel it", recs[0].ID, recs[0].Name)
	}
	tok, rec, err := store.Create(name)
	if err != nil {
		return "", token.Record{}, err
	}
	for _, old := range recs {
		if err := store.Revoke(old.ID); err != nil {
			return "", token.Record{}, fmt.Errorf("cancelling the previous token: %w", err)
		}
	}
	return tok, rec, nil
}

func dataDirFlag(fs *flag.FlagSet) *string {
	def := "burrowd-data"
	if home, err := os.UserHomeDir(); err == nil {
		def = filepath.Join(home, ".burrowd")
	}
	return fs.String("data-dir", def, "`directory` for tokens and certificates")
}

func tokenStore(dataDir string) *token.Store {
	return token.NewStore(filepath.Join(dataDir, "tokens"))
}

// parse applies BURROWD_* environment variables, then args, which win.
func parse(fs *flag.FlagSet, args []string) error {
	var err error
	fs.VisitAll(func(f *flag.Flag) {
		key := "BURROWD_" + strings.ToUpper(strings.ReplaceAll(f.Name, "-", "_"))
		if v, ok := os.LookupEnv(key); ok && err == nil {
			if e := fs.Set(f.Name, v); e != nil {
				err = fmt.Errorf("%s: %w", key, e)
			}
		}
	})
	if err != nil {
		return err
	}
	return fs.Parse(args)
}
