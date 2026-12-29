package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/krish2005tech/burrow/internal/client"
	"github.com/krish2005tech/burrow/internal/config"

	"golang.org/x/term"
)

func runLogin(args []string) error {
	fs := flag.NewFlagSet("burrow login", flag.ContinueOnError)
	server := fs.String("server", "", "server `url`, e.g. https://tunnel.example.com")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *server == "" || fs.NArg() > 0 {
		return errors.New("usage: burrow login --server <url>")
	}
	if err := client.CheckServerURL(*server); err != nil {
		return err
	}
	token, err := promptToken()
	if err != nil {
		return err
	}
	path, err := config.DefaultPath()
	if err != nil {
		return err
	}
	if err := config.Save(path, config.Config{Server: *server, Token: token}); err != nil {
		return err
	}
	fmt.Println("Saved to", path)
	return nil
}

// promptToken offers no flag for the token on purpose: arguments end up in
// shell history and process listings.
func promptToken() (string, error) {
	fd := int(os.Stdin.Fd())
	var line string
	if term.IsTerminal(fd) {
		fmt.Fprint(os.Stderr, "Token (input hidden): ")
		b, err := term.ReadPassword(fd)
		fmt.Fprintln(os.Stderr)
		if err != nil {
			return "", err
		}
		line = string(b)
	} else {
		var err error
		line, err = bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return "", err
		}
	}
	token := strings.TrimSpace(line)
	if token == "" {
		return "", errors.New("no token given")
	}
	return token, nil
}
