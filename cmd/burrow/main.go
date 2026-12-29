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
	"strconv"
	"strings"
	"syscall"

	"github.com/krish2005tech/burrow/internal/client"
	"github.com/krish2005tech/burrow/internal/config"
)

// version is set by the linker in release builds.
var version = "dev"

const usage = `burrow exposes a local port at a public URL.

Usage:
  burrow login --server URL       save the server and your token
  burrow http PORT [flags]        open a tunnel to localhost:PORT
  burrow http HOST:PORT [flags]   open a tunnel to another address
  burrow guest create [--time 1h] make a token that lends the server to a friend
  burrow guest status             show who is live and the time left
  burrow guest revoke             cancel the guest token and cut its tunnel
  burrow version

Examples:
  burrow http 3000
  burrow http 3000 --server URL --guest --token TOKEN    (as a guest)

Run "burrow http --help" for its flags. BURROW_SERVER and BURROW_TOKEN override
the saved configuration.
`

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
		args = []string{"help"}
	}
	switch args[0] {
	case "http":
		return runHTTP(ctx, args[1:])
	case "guest":
		return runGuest(ctx, args[1:])
	case "login":
		return runLogin(args[1:])
	case "version", "--version":
		fmt.Println("burrow", version)
		return nil
	case "help", "--help", "-h":
		fmt.Print(usage)
		return nil
	default:
		return fmt.Errorf("unknown command %q; run: burrow help", args[0])
	}
}

func runHTTP(ctx context.Context, args []string) error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	fs := flag.NewFlagSet("burrow http", flag.ContinueOnError)
	subdomain := fs.String("subdomain", "", "requested subdomain `name` (default random; ignored by single-host servers)")
	guest := fs.Bool("guest", false, "connect with a guest token instead of your saved login")
	guestToken := fs.String("token", "", "guest `token`, with --guest")
	server := fs.String("server", cfg.Server, "server `url`")
	hostHeader := fs.String("host-header", "", "Host header `value` sent to the local app; \"rewrite\" uses the local address")
	positional, err := parseInterspersed(fs, args)
	if err != nil {
		return err
	}
	if len(positional) != 1 {
		return errors.New("usage: burrow http <port|host:port> [flags]")
	}
	if *guest != (*guestToken != "") {
		return errors.New("--guest and --token go together; to save your own token, run: burrow login --server <url>")
	}
	if *guest {
		if *server == "" {
			return errors.New("a guest needs --server <url>")
		}
		cfg.Token = *guestToken
	}
	if *server == "" || cfg.Token == "" {
		return errors.New("not logged in; run: burrow login --server <url>")
	}
	local, err := localAddr(positional[0])
	if err != nil {
		return err
	}
	out := newUI()
	if *hostHeader == "rewrite" {
		*hostHeader = local
	}
	c, err := client.New(client.Options{
		ServerURL:      *server,
		Token:          cfg.Token,
		Subdomain:      *subdomain,
		HostHeader:     *hostHeader,
		LocalAddr:      local,
		OnConnected:    func(url string) { out.connected(url, local) },
		OnDisconnected: out.disconnected,
		OnRequest:      out.request,
		OnLocalError:   out.localError,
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
func localAddr(arg string) (string, error) {
	host, port := "localhost", arg
	if strings.Contains(arg, ":") {
		var err error
		if host, port, err = net.SplitHostPort(arg); err != nil || host == "" {
			return "", fmt.Errorf("invalid address %q, want a port or host:port", arg)
		}
	}
	if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
		return "", fmt.Errorf("invalid port %q", port)
	}
	return net.JoinHostPort(host, port), nil
}
