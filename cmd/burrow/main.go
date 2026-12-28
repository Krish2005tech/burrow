// Command burrow exposes a local port through a burrowd server.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"

	"burrow/internal/client"
	"burrow/internal/config"
	"burrow/internal/protocol"
)

const usage = `usage:
  burrow login --server <url>
  burrow http <port|host:port> [--subdomain name] [--host-header value] [--server url]`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, "burrow:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	switch args[0] {
	case "http":
		return runHTTP(ctx, args[1:])
	case "login":
		return runLogin(args[1:])
	default:
		return errors.New(usage)
	}
}

func runHTTP(ctx context.Context, args []string) error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	fs := flag.NewFlagSet("burrow http", flag.ContinueOnError)
	subdomain := fs.String("subdomain", "", "requested subdomain `name` (default random)")
	server := fs.String("server", cfg.Server, "server `url`")
	hostHeader := fs.String("host-header", "", "Host header `value` sent to the local app; \"rewrite\" uses the local address")
	positional, err := parseInterspersed(fs, args)
	if err != nil {
		return err
	}
	if len(positional) != 1 {
		return errors.New(usage)
	}
	if *server == "" || cfg.Token == "" {
		return errors.New("not logged in; run: burrow login --server <url>")
	}
	local := localAddr(positional[0])
	if *hostHeader == "rewrite" {
		*hostHeader = local
	}
	c, err := client.New(client.Options{
		ServerURL:   *server,
		Token:       cfg.Token,
		Subdomain:   *subdomain,
		HostHeader:  *hostHeader,
		LocalAddr:   local,
		OnConnected: func(url string) { fmt.Printf("%s -> %s\n", url, local) },
		OnDisconnected: func(err error, retryIn time.Duration) {
			fmt.Fprintf(os.Stderr, "%v; retrying in %v\n", err, retryIn.Round(100*time.Millisecond))
		},
		OnRequest: func(ev protocol.RequestEvent) {
			fmt.Printf("%s %s %d %v\n", ev.Method, ev.Path, ev.Status, ev.Duration.Round(time.Millisecond))
		},
		OnLocalError: func(err error) { fmt.Fprintln(os.Stderr, "local app unreachable:", err) },
	})
	if err != nil {
		return err
	}
	return c.Run(ctx)
}

// loadConfig reads the config file. BURROW_SERVER and BURROW_TOKEN override it,
// which suits CI jobs and containers.
func loadConfig() (config.Config, error) {
	path, err := config.DefaultPath()
	if err != nil {
		return config.Config{}, err
	}
	cfg, err := config.Load(path)
	if v := os.Getenv("BURROW_SERVER"); v != "" {
		cfg.Server = v
	}
	if v := os.Getenv("BURROW_TOKEN"); v != "" {
		cfg.Token = v
	}
	return cfg, err
}

// parseInterspersed allows flags after positional arguments, as in
// "burrow http 3000 --subdomain xyz". The flag package stops at the first
// positional.
func parseInterspersed(fs *flag.FlagSet, args []string) ([]string, error) {
	var positional []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		if fs.NArg() == 0 {
			return positional, nil
		}
		positional = append(positional, fs.Arg(0))
		args = fs.Args()[1:]
	}
}

// localAddr expands a bare port to localhost rather than 127.0.0.1, because
// some dev servers, Vite among them, may listen only on ::1.
func localAddr(arg string) string {
	if _, _, err := net.SplitHostPort(arg); err == nil {
		return arg
	}
	return net.JoinHostPort("localhost", arg)
}
