package server

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"os"

	"github.com/bacanoo-io/norca-mock-apm/pkg/storage"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/peer"
)

// ClientAuth is the client certificate policy of an mTLS listener.
type ClientAuth string

const (
	// ClientAuthDefault selects ClientAuthRequire when a client CA is set.
	ClientAuthDefault ClientAuth = ""
	// ClientAuthRequire rejects a handshake without a client certificate
	// signed by the client CA.
	ClientAuthRequire ClientAuth = "require"
	// ClientAuthVerifyIfGiven accepts a client without a certificate, but
	// verifies one that is sent.
	ClientAuthVerifyIfGiven ClientAuth = "verify-if-given"
)

// ParseClientAuth checks a --tls-client-auth value. The empty string is
// ClientAuthDefault.
func ParseClientAuth(s string) (ClientAuth, error) {
	switch mode := ClientAuth(s); mode {
	case ClientAuthDefault, ClientAuthRequire, ClientAuthVerifyIfGiven:
		return mode, nil
	default:
		return "", fmt.Errorf("invalid client auth %q: want %q or %q", s, ClientAuthRequire, ClientAuthVerifyIfGiven)
	}
}

// TLSConfig selects the certificates of the gRPC listener. The zero value is
// a plaintext listener.
type TLSConfig struct {
	// CertFile and KeyFile are the PEM server certificate (chain) and key.
	// Setting both enables TLS.
	CertFile string
	KeyFile  string
	// ClientCAFile is a PEM bundle of CAs that sign client certificates.
	// Setting it enables mTLS.
	ClientCAFile string
	// ClientAuth applies only with ClientCAFile.
	ClientAuth ClientAuth
}

// Enabled reports whether the listener serves TLS.
func (c TLSConfig) Enabled() bool {
	return c.CertFile != "" || c.KeyFile != ""
}

// MTLS reports whether client certificates are verified.
func (c TLSConfig) MTLS() bool {
	return c.ClientCAFile != ""
}

// effectiveClientAuth resolves ClientAuthDefault.
func (c TLSConfig) effectiveClientAuth() ClientAuth {
	if c.ClientAuth == ClientAuthDefault {
		return ClientAuthRequire
	}
	return c.ClientAuth
}

// validate checks that the fields form a usable combination without reading
// any file.
func (c TLSConfig) validate() error {
	if _, err := ParseClientAuth(string(c.ClientAuth)); err != nil {
		return err
	}
	switch {
	case c.CertFile == "" && c.KeyFile != "":
		return errors.New("tls key given without a tls cert")
	case c.CertFile != "" && c.KeyFile == "":
		return errors.New("tls cert given without a tls key")
	case c.ClientCAFile != "" && !c.Enabled():
		return errors.New("tls client ca needs a tls cert and key")
	case c.ClientAuth != ClientAuthDefault && c.ClientCAFile == "":
		return errors.New("tls client auth needs a tls client ca")
	}
	return nil
}

// ServerConfig loads the files and returns the listener's TLS settings, or
// nil without an error when TLS is not enabled.
func (c TLSConfig) ServerConfig() (*tls.Config, error) {
	if err := c.validate(); err != nil {
		return nil, err
	}
	if !c.Enabled() {
		return nil, nil //nolint:nilnil // nil means plaintext, as documented
	}

	cert, err := tls.LoadX509KeyPair(c.CertFile, c.KeyFile)
	if err != nil {
		return nil, fmt.Errorf("loading tls cert %q and key %q: %w", c.CertFile, c.KeyFile, err)
	}
	cfg := &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{cert},
	}
	if !c.MTLS() {
		return cfg, nil
	}

	pemBytes, err := os.ReadFile(c.ClientCAFile)
	if err != nil {
		return nil, fmt.Errorf("reading tls client ca: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pemBytes) {
		return nil, fmt.Errorf("tls client ca %q holds no PEM certificate", c.ClientCAFile)
	}
	cfg.ClientCAs = pool
	cfg.ClientAuth = tls.RequireAndVerifyClientCert
	if c.effectiveClientAuth() == ClientAuthVerifyIfGiven {
		cfg.ClientAuth = tls.VerifyClientCertIfGiven
	}
	return cfg, nil
}

// tlsMetaFromPeer describes the TLS connection of p, or returns nil for a
// plaintext connection. The client identity is read from the verified chain
// only, so it is never taken from an unverified certificate.
func tlsMetaFromPeer(p *peer.Peer) *storage.TLSMeta {
	var state tls.ConnectionState
	switch info := p.AuthInfo.(type) {
	case credentials.TLSInfo:
		state = info.State
	case *credentials.TLSInfo:
		state = info.State
	default:
		return nil
	}

	meta := &storage.TLSMeta{
		Version:    tls.VersionName(state.Version),
		Cipher:     tls.CipherSuiteName(state.CipherSuite),
		ServerName: state.ServerName,
	}
	if len(state.VerifiedChains) > 0 && len(state.VerifiedChains[0]) > 0 {
		leaf := state.VerifiedChains[0][0]
		meta.ClientCN = leaf.Subject.CommonName
		meta.ClientSANs = certSANs(leaf)
	}
	return meta
}

// certSANs lists the subject alternative names of cert with the prefixes
// openssl prints: DNS:, IP:, URI: and email:.
func certSANs(cert *x509.Certificate) []string {
	sans := make([]string, 0, len(cert.DNSNames)+len(cert.IPAddresses)+len(cert.URIs)+len(cert.EmailAddresses))
	for _, name := range cert.DNSNames {
		sans = append(sans, "DNS:"+name)
	}
	for _, ip := range cert.IPAddresses {
		sans = append(sans, "IP:"+ip.String())
	}
	for _, uri := range cert.URIs {
		sans = append(sans, "URI:"+uri.String())
	}
	for _, email := range cert.EmailAddresses {
		sans = append(sans, "email:"+email)
	}
	return sans
}
