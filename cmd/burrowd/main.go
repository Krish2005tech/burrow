// Command burrowd is the public side of burrow.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"burrow/internal/server"
	"burrow/internal/token"
)

const usage = `burrowd is the public side of burrow.

Usage:
  burrowd [flags]                      run the server
  burrowd token create [--name NAME]   print a new client token, once
  burrowd token list                   list tokens by ID
  burrowd token revoke ID              delete a token

Every flag can also be set in the environment: --data-dir is BURROWD_DATA_DIR.

Flags:
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// A second signal should kill the process if draining takes too long.
	context.AfterFunc(ctx, stop)

	var err error
	if args := os.Args[1:]; len(args) > 0 && args[0] == "token" {
		err = runToken(args[1:])
	} else {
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
	addr := fs.String("addr", "127.0.0.1:8080", "listen `address`")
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
	if !*dev {
		return errors.New("only --dev mode is implemented so far")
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
		Domain:              "localhost",
		Dev:                 *dev,
		Authenticate:        tokens.Authenticate,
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
	log.Info("listening", "addr", ln.Addr().String(), "domain", cfg.Domain)
	return server.New(cfg).Serve(ctx, ln)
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
		if err := parse(fs, args[1:]); err != nil {
			return err
		}
		tok, rec, err := tokenStore(*dataDir).Create(*name)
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
		fmt.Fprintln(tw, "ID\tCREATED\tNAME")
		for _, r := range recs {
			fmt.Fprintf(tw, "%s\t%s\t%s\n", r.ID, r.Created.Format(time.DateTime), r.Name)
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
