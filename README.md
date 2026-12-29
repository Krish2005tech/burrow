# burrow

Put a port on your computer at a public HTTPS address, through a server you run
yourself. A small, self-hosted ngrok.

```console
$ burrow http 3000
online   https://tunnel.example.com -> localhost:3000
14:02:11  GET     200    12.3ms  /
14:02:11  GET     304     2.1ms  /assets/app.js
14:02:15  POST    201    48.0ms  /api/orders
```

- Works behind NAT and firewalls: the client only dials out, over one WebSocket.
- Carries concurrent requests, streamed bodies, Server-Sent Events and WebSockets.
- Reconnects by itself and keeps its URL.
- Lends your address to a friend with a token that expires.

## The two parts

| | Program | Runs on | Set up |
| --- | --- | --- | --- |
| **Server** | `burrowd` | a Linux server with a public IP address | once |
| **Client** | `burrow` | your computer (Windows, macOS or Linux) | once, then `burrow http PORT` |

There are two ways to run the server:

| | One address | Wildcard domain |
| --- | --- | --- |
| URLs | always `https://tunnel.example.com` | `https://<any name>.example.com` |
| Tunnels at a time | one | many |
| Ports 80 and 443 | shared with other sites, through nginx | must be free |
| DNS | any provider, one record | Cloudflare, wildcard record and API token |
| Guide | [Setup](#setup), below | [Wildcard domain](#alternative-a-wildcard-domain) |

If you are unsure, take **one address**. To look around first without a server or
domain, [try it on one computer](#try-it-on-one-computer).

## Setup

You need:

- a Linux server with systemd that you can reach over SSH; these commands are for
  Ubuntu or Debian
- a domain name whose DNS records you can edit
- [Go](https://go.dev/dl/) 1.21 or newer on your computer, not on the server; it
  downloads the exact version burrow needs

`tunnel.example.com` stands for your own address throughout, and `you@server` for
your SSH login.

Only want to use a server that a friend runs? Skip to
[part 2](#part-2-the-client).

### Part 1: the server

**1. Point your address at the server.** At your DNS provider, add an `A` record
for `tunnel.example.com` with the server's IPv4 address. On Cloudflare, set it to
*DNS only* (grey cloud).

**2. Open ports 80 and 443** in the server's firewall. Many cloud providers have a
second firewall in their web console. Leave port 8005 closed; only nginx uses it.

**3. Get the code and build the server program** on your computer:

```sh
git clone https://github.com/krish2005tech/burrow.git
cd burrow
```

If `ssh you@server uname -m`
prints `aarch64`, use `arm64` instead of `amd64`.

```sh
# macOS, Linux, Git Bash
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o burrowd ./cmd/burrowd
```

```powershell
# Windows PowerShell
$env:CGO_ENABLED="0"; $env:GOOS="linux"; $env:GOARCH="amd64"
go build -o burrowd ./cmd/burrowd
$env:CGO_ENABLED=""; $env:GOOS=""; $env:GOARCH=""    # back to normal builds
```

**4. Copy it to the server** with its two configuration files, then log in:

```sh
scp burrowd deploy/single-host/burrowd.service deploy/single-host/nginx.conf you@server:
ssh you@server
```

Everything up to step 8 happens on the server.

**5. Put your address into both files.** Change the first line to yours:

```sh
ADDRESS=tunnel.example.com
sed -i "s/tunnel\.example\.com/$ADDRESS/g" burrowd.service nginx.conf
```

**6. Install and start burrowd:**

```sh
sudo useradd --system --shell /usr/sbin/nologin burrow
sudo install -m 755 burrowd /usr/local/bin/
sudo install -m 644 burrowd.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now burrowd
systemctl status burrowd --no-pager    # should say "active (running)"
```

**7. Set up nginx and HTTPS:**

```sh
sudo apt install -y nginx certbot python3-certbot-nginx
sudo install -m 644 nginx.conf "/etc/nginx/sites-available/$ADDRESS"
sudo ln -s "/etc/nginx/sites-available/$ADDRESS" /etc/nginx/sites-enabled/
sudo nginx -t && sudo systemctl reload nginx
sudo certbot --nginx -d "$ADDRESS" --redirect
```

**8. Create your token.** It is shown only once, so copy it now:

```sh
sudo -u burrow burrowd token create --name laptop --data-dir /var/lib/burrow
```

Open your address in a browser. "Tunnel not found" means that the server is ready.

### Part 2: the client

On your computer, with [Go](https://go.dev/dl/) installed. You do not need to clone
anything for this part:

```sh
go install github.com/krish2005tech/burrow/cmd/burrow@latest
burrow login --server https://tunnel.example.com    # paste the token from step 8
```

If `burrow` is not found, add Go's program folder to your `PATH`: the `bin` folder
inside the one that `go env GOPATH` prints.

Now start any app, say on port 3000, and run:

```sh
burrow http 3000
```

It is live at your address, for anyone, until you press Ctrl+C. To show another
port, stop and run it again with that port. For a frontend with a separate
backend, tunnel the frontend and let its dev server proxy the API.

### Lend it to a friend

While you are not using your address, a friend can. You make them a token:

```sh
burrow guest create              # lasts 1 hour
burrow guest create --time 5h    # from 1m up to 24h
```

This prints the command to send them, which looks like this:

```sh
burrow http 3000 --server https://tunnel.example.com --guest --token burrow_...
```

They need only the client, and no login:

```sh
go install github.com/krish2005tech/burrow/cmd/burrow@latest
```

If they do not have Go, build it for them in your clone, for example with
`GOOS=darwin GOARCH=arm64 go build ./cmd/burrow` for a recent Mac.

```sh
burrow guest status    # who is live, and how long the token still lasts
burrow guest revoke    # cuts them off
```

- You always win: connecting while the guest is live replaces their tunnel. Their
  client keeps trying and comes back when you stop.
- When a guest token expires or is revoked, its live tunnel is cut too.
- There is one guest token at a time. A new one cancels the old one.

### If something does not work

| You see | Likely cause |
| --- | --- |
| `502 Bad Gateway` from nginx | burrowd is not running: `sudo journalctl -u burrowd -n 50` |
| "Tunnel not found" | the server is fine, but no client is connected |
| "The local app is not responding" | nothing runs on the port you gave to `burrow http` |
| `is this a burrow server?` | wrong `--server` address, or nginx does not forward to burrowd |
| `invalid token` | log in again; if the token is lost, repeat step 8 with `--replace` |
| `... is already in use` | another `burrow` with the same token is running; stop it |
| certbot fails | the DNS record or port 80; `nslookup tunnel.example.com` must show your server |
| "Blocked request" from Vite | add `--host-header rewrite` |

**To update the server,** run `git pull` in your clone, build again as in step 3 and
copy `burrowd` over. Then run this on the server:
`sudo install -m 755 burrowd /usr/local/bin/ && sudo systemctl restart burrowd`.

**To update the client,** run the `go install` command from part 2 again.

Paths under `/_burrow/` belong to burrow. All others reach your app.

## Try it on one computer

No server, domain or certificate is needed with `--dev`. In a clone of this
repository:

```sh
go build -o bin/ ./cmd/...

bin/burrowd token create --name laptop    # prints the token, only this once
bin/burrowd --dev                         # serves http://localhost:8080
```

In a second terminal, with something running on port 3000:

```sh
bin/burrow login --server http://localhost:8080    # paste the token
bin/burrow http 3000 --subdomain xyz
```

Open <http://xyz.localhost:8080>. Chrome and Firefox resolve `*.localhost`
themselves. If another tool does not, set the header by hand:
`curl -H 'Host: xyz.localhost' http://localhost:8080/`.

## Alternative: a wildcard domain

Here every tunnel gets its own name, several can be live at once, and burrowd
handles HTTPS itself, with a wildcard certificate that it issues and renews.

You need a VPS with ports 80 and 443 free, and a domain whose DNS is hosted at
Cloudflare. For another DNS host see [Other DNS providers](#other-dns-providers).

### 1. DNS

Add one record, or two with IPv6:

| Type | Name | Content | Proxy status |
| --- | --- | --- | --- |
| `A` | `*` | your VPS's IPv4 address | DNS only |
| `AAAA` | `*` | your VPS's IPv6 address, if any | DNS only |

The wildcard also covers `tunnel.<domain>`, which clients connect to. DNS records
you already have, such as `www`, take precedence over it and keep working. To
keep tunnels apart from an existing site, use a subdomain: record `*.t` and domain
`t.example.com`.

Then create a Cloudflare API token under *My Profile > API Tokens* with the
permissions **Zone / Zone / Read** and **Zone / DNS / Edit**, limited to this one
zone. The server uses it to prove that you own the domain.

### 2a. Docker Compose

```sh
cp .env.example .env     # fill in the domain and the Cloudflare token
chmod 600 .env
docker compose up -d --build
docker compose logs -f   # wait for "certificate obtained successfully"
docker compose exec burrowd burrowd token create --name laptop
```

### 2b. systemd

```sh
CGO_ENABLED=0 GOOS=linux go build -o burrowd ./cmd/burrowd   # GOARCH=arm64 for ARM
# copy burrowd, .env.example and deploy/burrowd.service to the VPS; then there:

sudo useradd --system --shell /usr/sbin/nologin burrow
sudo install -m 755 burrowd /usr/local/bin/
sudo install -D -m 600 .env.example /etc/burrow/burrowd.env
sudoedit /etc/burrow/burrowd.env
sudo install -m 644 burrowd.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now burrowd
sudo journalctl -fu burrowd    # wait for "certificate obtained successfully"
sudo -u burrow burrowd token create --name laptop --data-dir /var/lib/burrow
```

### 3. Connect

Install the client as in [part 2](#part-2-the-client), then:

```sh
burrow login --server https://tunnel.example.com
burrow http 3000 --subdomain xyz
```

If the certificate does not arrive, set `BURROWD_ACME_CA` to the staging URL from
`.env.example` while you investigate, so that failed attempts do not use up Let's
Encrypt's rate limits. Failures are retried automatically.

## How it works

This shows the wildcard setup. With one address, nginx sits in front of burrowd and
there is a single tunnel, but the rest is the same.

```mermaid
flowchart LR
    V[Visitor] -- "https://xyz.example.com" --> R
    subgraph VPS [burrowd on your VPS]
        R[Host lookup in registry] --> P[ReverseProxy]
    end
    subgraph Laptop [Your machine, behind NAT]
        C[burrow client] -- TCP --> A[Local app :3000]
    end
    P == "one yamux stream per request" ==> C
    C -. "dials wss://tunnel.example.com/_burrow/connect" .-> VPS
```

1. The client opens a WebSocket to `tunnel.<domain>/_burrow/connect` and runs
   [yamux](https://github.com/hashicorp/yamux) over it, which multiplexes many
   streams over that one connection.
2. On the first stream it sends a JSON handshake with the protocol version, its
   token and the subdomain it wants. The server answers with the public URL or a
   typed error. The stream stays open and carries the live request log.
3. For each public request the server finds the tunnel by `Host` header, opens a
   new stream and proxies the request over it. The client connects that stream to
   the local port and copies bytes, without looking at them.

| Path | Contents |
| --- | --- |
| `cmd/burrow`, `cmd/burrowd` | command-line front ends |
| `internal/protocol` | handshake messages and error codes |
| `internal/wire` | WebSocket to yamux, shared by both sides |
| `internal/server` | registry, handshake, proxying, limits, error pages |
| `internal/client` | dialing, reconnecting, piping to the local app |
| `internal/token`, `internal/config`, `internal/tlscert` | tokens, client config, certificates |
| `internal/e2e` | tests with server, client and app in one process |

## Reference

### Client

| Command | |
| --- | --- |
| `burrow login --server URL` | save server and token to `~/.burrow/config.yaml` |
| `burrow http PORT` | tunnel to `localhost:PORT`; `HOST:PORT` also works |
| `  --subdomain NAME` | ask for a name; random by default |
| `  --host-header VALUE` | send this `Host` to the app; `rewrite` means its local address |
| `  --server URL` | use another server once |
| `  --guest --token TOKEN` | connect with a guest token, without a login |
| `burrow guest create [--time 1h]` | make a guest token; cancels the previous one |
| `burrow guest status`, `revoke` | see who is live; end guest access |

`BURROW_SERVER` and `BURROW_TOKEN` override the config file.

**Vite and other dev servers** may answer "Blocked request. This host is not
allowed", because they see the public host name. Either allow it in the dev
server (`server.allowedHosts` in Vite), or pass `--host-header rewrite`.

A line is logged when its request ends, so WebSockets and SSE streams appear once
they close. `499` means that the visitor left before the answer.

### Server

Run `burrowd --help` for the full list. Each flag can be set in the environment:
`--max-header-bytes` is `BURROWD_MAX_HEADER_BYTES`. Flags win.

| Flag | Default | |
| --- | --- | --- |
| `--domain` | | parent of all tunnel names |
| `--single-host` | | one address for all tunnels, plain HTTP on `127.0.0.1:8005` for a proxy |
| `--dev` | off | plain HTTP on `127.0.0.1:8080` |
| `--addr`, `--http-addr` | `:443`, `:80` | HTTPS, and the redirect to it |
| `--data-dir` | `~/.burrowd` | tokens and certificates |
| `--dns-provider` | `cloudflare` | reads `CLOUDFLARE_API_TOKEN` |
| `--max-tunnels-per-token` | 5 | |
| `--max-streams-per-tunnel` | 200 | concurrent requests; more get a 503 |
| `--max-header-bytes`, `--header-timeout` | 64 KiB, 10s | |
| `--shutdown-grace` | 10s | time for running requests to finish |

`burrowd token create`, `list` and `revoke` take effect without a restart. There is
one owner token; `token create --replace` cancels it and makes a new one.

### Other DNS providers

Any [libdns](https://github.com/libdns) provider works. Add its constructor to the
`providers` map in `internal/tlscert/tlscert.go`, then select it with
`--dns-provider`.

## Security

**A tunnel makes a local app public.** Anyone with the URL can reach it, and dev
servers are rarely built for that. Random names cannot be guessed, but names you
choose can. Burrow does not authenticate visitors; your app has to.

What burrow does:

- **Tokens** hold 256 random bits. The server stores only SHA-256 hashes and
  compares them in constant time. A slow password hash would add nothing, since
  there is nothing guessable to protect. Tokens are never logged.
- **The client refuses plain HTTP** to anything but localhost, so a mistyped URL
  cannot leak the token. Its config file has mode 0600. On Windows, which has no
  such modes, your profile folder's permissions apply.
- **Forwarding headers** sent by visitors (`X-Forwarded-*`, `Forwarded`,
  `X-Real-IP`) are dropped and replaced, so apps can trust `X-Forwarded-For`.
- **Unauthenticated clients** get 10 seconds, a small message and one stream, and
  only 256 of them may be pending at a time.
- **The request log** omits query strings, which often carry secrets, and the
  client strips control characters before printing.

What to know before relying on it:

- The server sees all traffic in clear text, because TLS ends there.
- Revoking with `burrowd token revoke` or replacing the owner token stops new
  connections. To cut a tunnel that is already open, restart the server.
  `burrow guest revoke` does cut it.
- The owner token is not tied to a machine. Whoever copies it can connect as you.
- With `--single-host`, the server trusts the `X-Real-IP` header, so only the
  proxy may be able to reach its port.
- Tunnels under one domain are *same-site* to browsers, and one app can set
  cookies for the whole parent domain. Do not share a server between people who
  do not trust each other, or put tunnels under a domain with sensitive cookies.
- There is no rate limit per visitor address, only the limits listed above.
- The data directory holds the certificate's private key. Keep it private.

## Design decisions

**One TCP connection, and head-of-line blocking.** All of a tunnel's streams share
one WebSocket. That passes through NATs, firewalls and proxies, needs one
handshake and one heartbeat, and makes a new stream free of round trips. The price
is that TCP delivers bytes strictly in order: when one packet is lost, *every*
stream waits for its retransmission, including those whose data has arrived. On a
good link this goes unnoticed. On a lossy one, many parallel requests suffer
together. HTTP/2 has the same weakness, and QUIC was designed to remove it by
ordering each stream separately. QUIC needs UDP, however, which some networks
block, so it would have to be an addition with this as the fallback. A pool of
connections would be the simpler mitigation.

This is separate from a *slow reader*, which does not block others: yamux gives
each stream its own flow-control window. That window (512 KiB) also limits a
single stream to window / RTT, or about 5 MB/s at 100 ms. A larger one would be
faster on long links but let slow visitors tie up more server memory.

**One stream per request, no pooling.** Opening a stream costs no round trip, so
reuse would save little. It would add a race in which a request is sent down a
stream just as the local app closes it. It also makes the stream limit exact.

**The client does not parse HTTP.** It copies bytes, so upgrades and unusual
responses need no special handling. The log comes from the server, which also sees
the requests that never reach the client.

**Upgraded connections close as a whole.** `ReverseProxy` would half-close and
wait for the other side. A visitor that never hangs up could then hold a slot and
block shutdown.

**Reclaiming a name.** After a network change the client is back in a second, but
the server may take 40 seconds to notice that the old connection is dead. Each
client process therefore sends a random instance ID, and a matching ID with the
same token takes the name over. A second process with that token is refused. While
a client is away its name is not held, so another client could claim it.

**No blanket timeouts.** Only headers and idle keep-alive connections are timed.
A limit on whole requests would cut SSE, WebSockets and large uploads. Dead peers
are found by heartbeats instead.

**Dependencies.** Everything else is standard library.

| Module | Why |
| --- | --- |
| `coder/websocket` | the standard library has no WebSocket; this one offers a `net.Conn` |
| `hashicorp/yamux` | multiplexing with flow control is easy to get subtly wrong |
| `caddyserver/certmagic`, `libdns/cloudflare` | `x/crypto/acme` leaves storage, renewal and DNS-01 to the caller |
| `go.yaml.in/yaml/v3` | the config format is YAML; this is the maintained fork |
| `golang.org/x/term` | hides the token while it is typed |
| `miekg/dns`, `libdns/libdns` | tests only, though CertMagic already pulls them in |

## Development

```sh
go test -race ./...    # needs a C compiler for the race detector
```

The suite covers 100 simultaneous requests, 100 MB bodies in both directions,
WebSockets, SSE, dropped and silently dead connections, all refusals and limits,
TLS, and goroutine leaks. One test issues a wildcard certificate through DNS-01
against Pebble, Let's Encrypt's test CA. It is skipped unless `PEBBLE` is set:

```sh
go install github.com/letsencrypt/pebble/v2/cmd/pebble@v2.10.3
PEBBLE="$(go env GOPATH)/bin/pebble" go test -race ./internal/tlscert
```
