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

	"burrow/internal/client"
)

const usage = "usage: burrow http <port|host:port> [--subdomain name] [--server url]"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, "burrow:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] != "http" {
		return errors.New(usage)
	}
	fs := flag.NewFlagSet("burrow http", flag.ContinueOnError)
	subdomain := fs.String("subdomain", "", "requested subdomain `name` (default random)")
	server := fs.String("server", "http://localhost:8080", "server `url`")
	positional, err := parseInterspersed(fs, args[1:])
	if err != nil {
		return err
	}
	if len(positional) != 1 {
		return errors.New(usage)
	}
	local := localAddr(positional[0])
	c, err := client.New(client.Options{
		ServerURL:    *server,
		Subdomain:    *subdomain,
		LocalAddr:    local,
		OnConnected:  func(url string) { fmt.Printf("%s -> %s\n", url, local) },
		OnLocalError: func(err error) { fmt.Fprintln(os.Stderr, "local app unreachable:", err) },
	})
	if err != nil {
		return err
	}
	return c.Run(ctx)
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
