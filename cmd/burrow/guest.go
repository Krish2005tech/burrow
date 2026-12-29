package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/krish2005tech/burrow/internal/client"
	"github.com/krish2005tech/burrow/internal/protocol"
)

const guestUsage = "usage: burrow guest create [--time 1h] | status | revoke"

// runGuest manages the token that lends the server to someone else.
func runGuest(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New(guestUsage)
	}
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	fs := flag.NewFlagSet("burrow guest "+args[0], flag.ContinueOnError)
	ttl := time.Hour
	if args[0] == "create" {
		fs.DurationVar(&ttl, "time", ttl, "how long the token lasts, from 1m to 24h")
	}
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return errors.New(guestUsage)
	}
	if cfg.Server == "" || cfg.Token == "" {
		return errors.New("not logged in; run: burrow login --server <url>")
	}
	switch args[0] {
	case "create":
		reply, err := client.CreateGuest(ctx, cfg.Server, cfg.Token, ttl)
		if err != nil {
			return err
		}
		printInvite(os.Stdout, cfg.Server, reply)
	case "status":
		reply, err := client.GuestStatus(ctx, cfg.Server, cfg.Token)
		if err != nil {
			return err
		}
		printStatus(os.Stdout, reply, time.Now())
	case "revoke":
		if _, err := client.RevokeGuest(ctx, cfg.Server, cfg.Token); err != nil {
			return err
		}
		fmt.Println("Guest access is off.")
	default:
		return errors.New(guestUsage)
	}
	return nil
}

func printInvite(w io.Writer, server string, reply protocol.GuestReply) {
	fmt.Fprintf(w, "Guest token, valid until %s. Any earlier one no longer works.\n", reply.Expires.Local().Format("Mon 15:04"))
	fmt.Fprintf(w, "Send your friend this command (3000 is the port of their app):\n\n")
	fmt.Fprintf(w, "  burrow http 3000 --server %s --guest --token %s\n", server, reply.Token)
}

func printStatus(w io.Writer, reply protocol.GuestReply, now time.Time) {
	live := "nobody"
	switch {
	case reply.OwnerLive:
		live = "you"
	case reply.GuestLive:
		live = "your guest"
	}
	token := "none"
	if !reply.Expires.IsZero() {
		token = fmt.Sprintf("valid until %s (%v left)", reply.Expires.Local().Format("Mon 15:04"), reply.Expires.Sub(now).Round(time.Second))
	}
	fmt.Fprintf(w, "live now:     %s\nguest token:  %s\n", live, token)
}
