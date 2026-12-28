// Package tlscert obtains and renews the server's wildcard certificate.
package tlscert

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/caddyserver/certmagic"
	"github.com/libdns/cloudflare"
)

// providers maps names to DNS provider constructors. Any libdns provider fits:
// to support another one, add it here. Credentials come from the environment
// only, because flags are visible in process listings.
var providers = map[string]func() (certmagic.DNSProvider, error){
	"cloudflare": func() (certmagic.DNSProvider, error) {
		token := os.Getenv("CLOUDFLARE_API_TOKEN")
		if token == "" {
			return nil, errors.New("CLOUDFLARE_API_TOKEN is not set")
		}
		return &cloudflare.Provider{APIToken: token}, nil
	},
}

// Providers lists the supported DNS provider names.
func Providers() string {
	return strings.Join(slices.Sorted(maps.Keys(providers)), ", ")
}

type Options struct {
	// Domain is the parent domain; the certificate covers *.Domain.
	Domain string
	// Email receives expiry warnings from the CA. Optional.
	Email string
	// CA is the ACME directory URL. Empty means Let's Encrypt.
	CA string
	// Provider names the DNS provider that hosts Domain.
	Provider string
	// StorageDir holds the ACME account and certificates. Losing it means
	// requesting a new certificate, which CAs rate limit.
	StorageDir string

	// Set by tests.
	dns       certmagic.DNSProvider
	resolvers []string
	roots     *x509.CertPool
}

// Manage starts obtaining the certificate and keeps it renewed until ctx is
// cancelled. It returns at once: failures are retried in the background with
// backoff, since exiting on them would let a restart loop burn through the CA's
// rate limits. Call stop to release the certificate cache.
func Manage(ctx context.Context, o Options) (_ *tls.Config, stop func(), err error) {
	if o.dns == nil {
		newProvider, ok := providers[o.Provider]
		if !ok {
			return nil, nil, fmt.Errorf("unknown DNS provider %q (supported: %s)", o.Provider, Providers())
		}
		if o.dns, err = newProvider(); err != nil {
			return nil, nil, fmt.Errorf("DNS provider %s: %w", o.Provider, err)
		}
	}

	var cfg *certmagic.Config
	cache := certmagic.NewCache(certmagic.CacheOptions{
		GetConfigForCert: func(certmagic.Certificate) (*certmagic.Config, error) { return cfg, nil },
	})
	cfg = certmagic.New(cache, certmagic.Config{
		Storage: &certmagic.FileStorage{Path: o.StorageDir},
	})
	issuer := certmagic.ACMEIssuer{
		CA:           o.CA,
		Email:        o.Email,
		Agreed:       true,
		TrustedRoots: o.roots,
		// Only DNS-01 can issue wildcards. It also needs no inbound port.
		DisableHTTPChallenge:    true,
		DisableTLSALPNChallenge: true,
		DNS01Solver: &certmagic.DNS01Solver{
			DNSManager: certmagic.DNSManager{DNSProvider: o.dns, Resolvers: o.resolvers},
		},
	}
	if o.CA != "" {
		// Otherwise retries would go to Let's Encrypt's staging CA.
		issuer.TestCA = o.CA
	}
	cfg.Issuers = []certmagic.Issuer{certmagic.NewACMEIssuer(cfg, issuer)}

	if err := cfg.ManageAsync(ctx, []string{"*." + o.Domain}); err != nil {
		cache.Stop()
		return nil, nil, err
	}
	tlsConfig := cfg.TLSConfig()
	tlsConfig.NextProtos = []string{"h2", "http/1.1"}
	return tlsConfig, cache.Stop, nil
}
