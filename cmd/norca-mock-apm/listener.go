package main

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/bacanoo-io/norca-mock-apm/pkg/instance"
	"github.com/bacanoo-io/norca-mock-apm/pkg/server"
	"github.com/spf13/cobra"
)

// listenerFlags holds the gRPC listener flags shared by start and restart.
type listenerFlags struct {
	tlsCert        string
	tlsKey         string
	tlsClientCA    string
	tlsClientAuth  string
	requireHeaders []string
}

var listenerOpts listenerFlags

// addListenerFlags registers the listener flags on cmd. Only one command runs
// per process, so start and restart share listenerOpts.
func addListenerFlags(cmd *cobra.Command) {
	fs := cmd.Flags()
	fs.StringVar(&listenerOpts.tlsCert, "tls-cert", "", "PEM server certificate for the gRPC listener; with --tls-key it enables TLS (default plaintext)")
	fs.StringVar(&listenerOpts.tlsKey, "tls-key", "", "PEM private key of --tls-cert")
	fs.StringVar(&listenerOpts.tlsClientCA, "tls-client-ca", "", "PEM CA bundle for client certificates; enables mTLS (needs --tls-cert)")
	fs.StringVar(&listenerOpts.tlsClientAuth, "tls-client-auth", "", `client certificate policy with --tls-client-ca: "require" (the default) or "verify-if-given"`)
	// StringArray, not StringSlice: a header value may contain commas.
	fs.StringArrayVar(&listenerOpts.requireHeaders, "require-header", nil, "require metadata key=value on every export request (repeatable; key case-insensitive, value exact); others get Unauthenticated")
}

// grpcConfig validates the flags and returns the listener configuration with
// absolute file paths, so a daemon started in another directory finds them.
// It loads the TLS files once to report a bad file before anything starts.
func (f listenerFlags) grpcConfig() (server.GRPCConfig, error) {
	clientAuth, err := server.ParseClientAuth(f.tlsClientAuth)
	if err != nil {
		return server.GRPCConfig{}, fmt.Errorf("--tls-client-auth: %w", err)
	}

	tlsCfg := server.TLSConfig{ClientAuth: clientAuth}
	for _, p := range []struct {
		dst  *string
		path string
		flag string
	}{
		{dst: &tlsCfg.CertFile, path: f.tlsCert, flag: "--tls-cert"},
		{dst: &tlsCfg.KeyFile, path: f.tlsKey, flag: "--tls-key"},
		{dst: &tlsCfg.ClientCAFile, path: f.tlsClientCA, flag: "--tls-client-ca"},
	} {
		if p.path == "" {
			continue
		}
		abs, err := filepath.Abs(p.path)
		if err != nil {
			return server.GRPCConfig{}, fmt.Errorf("%s: %w", p.flag, err)
		}
		*p.dst = abs
	}
	if _, err := tlsCfg.ServerConfig(); err != nil {
		return server.GRPCConfig{}, err
	}

	cfg := server.GRPCConfig{
		TLS:             tlsCfg,
		RequiredHeaders: make([]server.RequiredHeader, 0, len(f.requireHeaders)),
		Logger:          slog.New(slog.NewTextHandler(os.Stderr, nil)),
	}
	for _, arg := range f.requireHeaders {
		h, err := server.ParseRequiredHeader(arg)
		if err != nil {
			return server.GRPCConfig{}, fmt.Errorf("--require-header: %w", err)
		}
		cfg.RequiredHeaders = append(cfg.RequiredHeaders, h)
	}
	return cfg, nil
}

// daemonArgs returns the flags that give the daemon child the configuration
// cfg. Header values travel on the child's command line, as they did on the
// parent's.
func daemonArgs(cfg server.GRPCConfig, rawHeaders []string) []string {
	var args []string
	if cfg.TLS.CertFile != "" {
		args = append(args, "--tls-cert", cfg.TLS.CertFile)
	}
	if cfg.TLS.KeyFile != "" {
		args = append(args, "--tls-key", cfg.TLS.KeyFile)
	}
	if cfg.TLS.ClientCAFile != "" {
		args = append(args, "--tls-client-ca", cfg.TLS.ClientCAFile)
	}
	if cfg.TLS.ClientAuth != server.ClientAuthDefault {
		args = append(args, "--tls-client-auth", string(cfg.TLS.ClientAuth))
	}
	for _, h := range rawHeaders {
		args = append(args, "--require-header="+h)
	}
	return args
}

// describeTLS renders the TLS settings in one line for terminal output.
func describeTLS(l instance.Listener) string {
	if !l.TLS {
		return "off (plaintext)"
	}
	if !l.MTLS {
		return "on"
	}
	return fmt.Sprintf("on, mTLS %s", l.ClientAuth)
}

// describeHeaders renders the required headers for the startup banner, with
// credential-like values redacted.
func describeHeaders(headers []server.RequiredHeader) string {
	if len(headers) == 0 {
		return "none"
	}
	parts := make([]string, 0, len(headers))
	for _, h := range headers {
		parts = append(parts, h.String())
	}
	return strings.Join(parts, ", ")
}

// describeHeaderKeys renders required header keys for status output.
func describeHeaderKeys(keys []string) string {
	if len(keys) == 0 {
		return "none"
	}
	return strings.Join(keys, ", ")
}
