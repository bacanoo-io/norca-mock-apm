package server

import (
	"path/filepath"
	"reflect"
	"testing"

	"github.com/bacanoo-io/norca-mock-apm/pkg/instance"
	"github.com/bacanoo-io/norca-mock-apm/pkg/storage"
)

func TestNewGRPCServer_InvalidConfig(t *testing.T) {
	stor, err := storage.NewStorage(t.TempDir(), true)
	if err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(t.TempDir(), "missing.pem")

	tests := []struct {
		name string
		cfg  GRPCConfig
	}{
		{name: "zero required header", cfg: GRPCConfig{RequiredHeaders: []RequiredHeader{{}}}},
		{name: "missing tls files", cfg: GRPCConfig{TLS: TLSConfig{CertFile: missing, KeyFile: missing}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if srv, err := NewGRPCServer(0, stor, tt.cfg); err == nil {
				srv.Stop()
				t.Fatal("NewGRPCServer succeeded, want an error")
			}
		})
	}
}

func TestGRPCConfig_Listener(t *testing.T) {
	mustHeader := func(s string) RequiredHeader {
		h, err := ParseRequiredHeader(s)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}

	tests := []struct {
		name     string
		cfg      GRPCConfig
		expected instance.Listener
	}{
		{
			name:     "plaintext without headers",
			cfg:      GRPCConfig{},
			expected: instance.Listener{RequiredHeaderKeys: []string{}},
		},
		{
			name: "mtls with default client auth",
			cfg:  GRPCConfig{TLS: TLSConfig{CertFile: "/c.pem", KeyFile: "/k.pem", ClientCAFile: "/ca.pem"}},
			expected: instance.Listener{
				TLS: true, MTLS: true, ClientAuth: "require",
				CertFile: "/c.pem", KeyFile: "/k.pem", ClientCAFile: "/ca.pem",
				RequiredHeaderKeys: []string{},
			},
		},
		{
			name: "header keys only and once",
			cfg: GRPCConfig{RequiredHeaders: []RequiredHeader{
				mustHeader("Authorization=Bearer s3cret"),
				mustHeader("x-tenant=a"),
				mustHeader("x-tenant=b"),
			}},
			expected: instance.Listener{RequiredHeaderKeys: []string{"authorization", "x-tenant"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.cfg.Listener(); !reflect.DeepEqual(got, tt.expected) {
				t.Fatalf("Listener() = %+v, want %+v", got, tt.expected)
			}
		})
	}
}
