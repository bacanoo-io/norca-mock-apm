package server

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// testCA is an ephemeral certificate authority whose files live in a test's
// temporary directory; no key material is committed.
type testCA struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
	dir  string
	// file is the CA certificate in PEM.
	file string
}

// leafSpec describes a certificate issued by a testCA.
type leafSpec struct {
	cn    string
	dns   []string
	ips   []net.IP
	uris  []*url.URL
	usage x509.ExtKeyUsage
}

func newTestCA(t *testing.T, name string) *testCA {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generating ca key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          randomSerial(t),
		Subject:               pkix.Name{CommonName: name},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("creating ca certificate: %v", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parsing ca certificate: %v", err)
	}

	dir := t.TempDir()
	file := filepath.Join(dir, "ca.pem")
	writePEM(t, file, "CERTIFICATE", der)
	return &testCA{cert: cert, key: key, dir: dir, file: file}
}

// issue signs a leaf certificate and returns its PEM certificate and key
// files.
func (ca *testCA) issue(t *testing.T, spec leafSpec) (certFile, keyFile string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generating leaf key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: randomSerial(t),
		Subject:      pkix.Name{CommonName: spec.cn},
		DNSNames:     spec.dns,
		IPAddresses:  spec.ips,
		URIs:         spec.uris,
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{spec.usage},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		t.Fatalf("creating leaf certificate: %v", err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("marshaling leaf key: %v", err)
	}

	certFile = filepath.Join(ca.dir, spec.cn+".pem")
	keyFile = filepath.Join(ca.dir, spec.cn+"-key.pem")
	writePEM(t, certFile, "CERTIFICATE", der)
	writePEM(t, keyFile, "PRIVATE KEY", keyDER)
	return certFile, keyFile
}

// serverCert issues a certificate for localhost and 127.0.0.1.
func (ca *testCA) serverCert(t *testing.T) (certFile, keyFile string) {
	t.Helper()
	return ca.issue(t, leafSpec{
		cn:    "localhost",
		dns:   []string{"localhost"},
		ips:   []net.IP{net.IPv4(127, 0, 0, 1)},
		usage: x509.ExtKeyUsageServerAuth,
	})
}

// pool returns a certificate pool that trusts ca.
func (ca *testCA) pool() *x509.CertPool {
	p := x509.NewCertPool()
	p.AddCert(ca.cert)
	return p
}

func randomSerial(t *testing.T) *big.Int {
	t.Helper()
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		t.Fatalf("generating serial: %v", err)
	}
	return serial
}

func writePEM(t *testing.T, path, blockType string, der []byte) {
	t.Helper()
	data := pem.EncodeToMemory(&pem.Block{Type: blockType, Bytes: der})
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("writing %s: %v", path, err)
	}
}

func TestParseClientAuth(t *testing.T) {
	tests := []struct {
		input    string
		expected ClientAuth
		wantErr  bool
	}{
		{input: "", expected: ClientAuthDefault},
		{input: "require", expected: ClientAuthRequire},
		{input: "verify-if-given", expected: ClientAuthVerifyIfGiven},
		{input: "Require", wantErr: true},
		{input: "none", wantErr: true},
	}
	for _, tt := range tests {
		t.Run("value "+tt.input, func(t *testing.T) {
			got, err := ParseClientAuth(tt.input)
			if (err != nil) != tt.wantErr {
				t.Fatalf("ParseClientAuth(%q) error = %v, wantErr %v", tt.input, err, tt.wantErr)
			}
			if got != tt.expected {
				t.Fatalf("ParseClientAuth(%q) = %q, want %q", tt.input, got, tt.expected)
			}
		})
	}
}

func TestTLSConfig_ServerConfig(t *testing.T) {
	ca := newTestCA(t, "unit-ca")
	certFile, keyFile := ca.serverCert(t)
	notPEM := filepath.Join(t.TempDir(), "not-a-ca.pem")
	if err := os.WriteFile(notPEM, []byte("no certificate here\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(t.TempDir(), "missing.pem")

	tests := []struct {
		name           string
		cfg            TLSConfig
		wantErr        bool
		wantNil        bool
		wantClientAuth tls.ClientAuthType
	}{
		{name: "zero value is plaintext", cfg: TLSConfig{}, wantNil: true},
		{name: "key without cert", cfg: TLSConfig{KeyFile: keyFile}, wantErr: true},
		{name: "cert without key", cfg: TLSConfig{CertFile: certFile}, wantErr: true},
		{name: "client ca without cert", cfg: TLSConfig{ClientCAFile: ca.file}, wantErr: true},
		{name: "client auth without client ca", cfg: TLSConfig{CertFile: certFile, KeyFile: keyFile, ClientAuth: ClientAuthRequire}, wantErr: true},
		{name: "invalid client auth", cfg: TLSConfig{CertFile: certFile, KeyFile: keyFile, ClientCAFile: ca.file, ClientAuth: "always"}, wantErr: true},
		{name: "missing cert file", cfg: TLSConfig{CertFile: missing, KeyFile: keyFile}, wantErr: true},
		{name: "missing client ca file", cfg: TLSConfig{CertFile: certFile, KeyFile: keyFile, ClientCAFile: missing}, wantErr: true},
		{name: "client ca without pem certificate", cfg: TLSConfig{CertFile: certFile, KeyFile: keyFile, ClientCAFile: notPEM}, wantErr: true},
		{name: "tls only", cfg: TLSConfig{CertFile: certFile, KeyFile: keyFile}, wantClientAuth: tls.NoClientCert},
		{name: "mtls defaults to require", cfg: TLSConfig{CertFile: certFile, KeyFile: keyFile, ClientCAFile: ca.file}, wantClientAuth: tls.RequireAndVerifyClientCert},
		{name: "mtls verify if given", cfg: TLSConfig{CertFile: certFile, KeyFile: keyFile, ClientCAFile: ca.file, ClientAuth: ClientAuthVerifyIfGiven}, wantClientAuth: tls.VerifyClientCertIfGiven},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := tt.cfg.ServerConfig()
			if (err != nil) != tt.wantErr {
				t.Fatalf("ServerConfig() error = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantErr || tt.wantNil {
				if got != nil {
					t.Fatalf("ServerConfig() = %+v, want nil", got)
				}
				return
			}
			if got.MinVersion != tls.VersionTLS12 {
				t.Errorf("MinVersion = %#x, want TLS 1.2", got.MinVersion)
			}
			if got.ClientAuth != tt.wantClientAuth {
				t.Errorf("ClientAuth = %v, want %v", got.ClientAuth, tt.wantClientAuth)
			}
			if len(got.Certificates) != 1 {
				t.Errorf("Certificates = %d, want 1", len(got.Certificates))
			}
		})
	}
}

func TestCertSANs(t *testing.T) {
	spiffe, err := url.Parse("spiffe://norca.test/agent")
	if err != nil {
		t.Fatal(err)
	}
	cert := &x509.Certificate{
		DNSNames:       []string{"agent.norca.test"},
		IPAddresses:    []net.IP{net.IPv4(10, 0, 0, 7)},
		URIs:           []*url.URL{spiffe},
		EmailAddresses: []string{"ops@norca.test"},
	}
	expected := []string{"DNS:agent.norca.test", "IP:10.0.0.7", "URI:spiffe://norca.test/agent", "email:ops@norca.test"}
	if got := certSANs(cert); !slices.Equal(got, expected) {
		t.Fatalf("certSANs() = %q, want %q", got, expected)
	}
}
