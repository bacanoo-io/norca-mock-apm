package server

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"log/slog"
	"net"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bacanoo-io/norca-mock-apm/pkg/search"
	"github.com/bacanoo-io/norca-mock-apm/pkg/storage"
	collogspb "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	colmetricspb "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	metricspb "go.opentelemetry.io/proto/otlp/metrics/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/encoding/gzip"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

func TestGRPCAndAdminServerE2E(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "norca-server-test-*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	stor, err := storage.NewStorage(tempDir, true)
	if err != nil {
		t.Fatalf("failed to create storage: %v", err)
	}

	// Dynamic listeners
	grpcListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to listen grpc: %v", err)
	}
	defer grpcListener.Close()
	grpcPort := grpcListener.Addr().(*net.TCPAddr).Port

	adminListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to listen admin: %v", err)
	}
	defer adminListener.Close()
	adminPort := adminListener.Addr().(*net.TCPAddr).Port

	shutdownCh := make(chan struct{}, 1)
	grpcSrv, err := NewGRPCServer(grpcPort, stor, GRPCConfig{})
	if err != nil {
		t.Fatalf("NewGRPCServer: %v", err)
	}
	adminSrv := NewAdminServer(AdminConfig{
		AdminPort:  adminPort,
		GRPCPort:   grpcPort,
		PID:        os.Getpid(),
		Storage:    stor,
		ShutdownCh: shutdownCh,
	})

	go func() { _ = grpcSrv.Serve(grpcListener) }()
	go func() { _ = adminSrv.Serve(adminListener) }()
	defer grpcSrv.Stop()

	time.Sleep(100 * time.Millisecond)

	// Dial gRPC server
	conn, err := grpc.NewClient(
		grpcListener.Addr().String(),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		t.Fatalf("failed to dial grpc server: %v", err)
	}
	defer conn.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	// Attach metadata headers
	mdCtx := metadata.AppendToOutgoingContext(ctx, "authorization", "Basic dXNlcjpwYXNz", "x-custom", "custom-header")

	// 1. Send Log with body
	logsClient := collogspb.NewLogsServiceClient(conn)
	logResp, err := logsClient.Export(mdCtx, &collogspb.ExportLogsServiceRequest{
		ResourceLogs: []*logspb.ResourceLogs{
			{
				Resource: &resourcepb.Resource{
					Attributes: []*commonpb.KeyValue{
						{Key: "service.name", Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: "payment-gateway"}}},
					},
				},
				ScopeLogs: []*logspb.ScopeLogs{
					{
						LogRecords: []*logspb.LogRecord{
							{
								SeverityText: "ERROR",
								Body:         &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: "Database connection failed unexpectedly"}},
							},
						},
					},
				},
			},
		},
	})
	if err != nil || logResp == nil {
		t.Fatalf("Export logs failed: %v", err)
	}

	// 2. Send Metric
	metricsClient := colmetricspb.NewMetricsServiceClient(conn)
	metricResp, err := metricsClient.Export(mdCtx, &colmetricspb.ExportMetricsServiceRequest{
		ResourceMetrics: []*metricspb.ResourceMetrics{{}},
	})
	if err != nil || metricResp == nil {
		t.Fatalf("Export metrics failed: %v", err)
	}

	// 3. Send Trace
	traceClient := coltracepb.NewTraceServiceClient(conn)
	traceResp, err := traceClient.Export(mdCtx, &coltracepb.ExportTraceServiceRequest{
		ResourceSpans: []*tracepb.ResourceSpans{{}},
	})
	if err != nil || traceResp == nil {
		t.Fatalf("Export traces failed: %v", err)
	}

	// 4. Test Admin GetStatus
	status, err := GetStatus(ctx, adminPort)
	if err != nil {
		t.Fatalf("GetStatus failed: %v", err)
	}
	if status.Stats.LogsCount != 1 || status.Stats.MetricsCount != 1 || status.Stats.TracesCount != 1 {
		t.Fatalf("unexpected stats from admin status: %+v", status.Stats)
	}

	// 5. Test Assertion Query API (/api/v1/traces)
	tracesQuery, err := QueryRecords(ctx, adminPort, "traces", 10)
	if err != nil {
		t.Fatalf("QueryRecords traces failed: %v", err)
	}
	if tracesQuery.Count != 1 || len(tracesQuery.Records) != 1 {
		t.Fatalf("expected 1 trace record, got count=%d, records=%d", tracesQuery.Count, len(tracesQuery.Records))
	}

	// 6. Test Complex Text Search API (/api/v1/search)
	textSearch, err := SearchRecords(ctx, adminPort, search.QueryOptions{
		Query:       "Database connection",
		Mode:        "text",
		ServiceName: "payment-gateway",
	})
	if err != nil {
		t.Fatalf("SearchRecords text failed: %v", err)
	}
	if textSearch.Count != 1 {
		t.Fatalf("expected 1 text search match, got %d", textSearch.Count)
	}

	// 7. Test Vector / Semantic Search API
	vectorSearch, err := SearchRecords(ctx, adminPort, search.QueryOptions{
		Query:    "database sql connection error timeout",
		Mode:     "vector",
		MinScore: 0.1,
	})
	if err != nil {
		t.Fatalf("SearchRecords vector failed: %v", err)
	}
	if vectorSearch.Count != 1 {
		t.Fatalf("expected 1 vector search match, got %d", vectorSearch.Count)
	}

	// 8. Test Admin Reset
	if err := CallReset(ctx, adminPort); err != nil {
		t.Fatalf("CallReset failed: %v", err)
	}

	statusAfterReset, err := GetStatus(ctx, adminPort)
	if err != nil {
		t.Fatalf("GetStatus after reset failed: %v", err)
	}
	if statusAfterReset.Stats.LogsCount != 0 || statusAfterReset.Stats.MetricsCount != 0 || statusAfterReset.Stats.TracesCount != 0 {
		t.Fatalf("stats not zero after reset: %+v", statusAfterReset.Stats)
	}

	// 9. Test Admin Shutdown
	if err := CallShutdown(ctx, adminPort); err != nil {
		t.Fatalf("CallShutdown failed: %v", err)
	}

	select {
	case <-shutdownCh:
		// shutdown signal received successfully
	case <-time.After(2 * time.Second):
		t.Fatal("shutdown signal not received on shutdownCh")
	}
}

// testServer is a running gRPC receiver plus admin API on loopback ports.
type testServer struct {
	addr      string
	adminPort int
	storage   *storage.Storage
}

// startTestServer starts a receiver with cfg; t's cleanup stops it.
func startTestServer(t *testing.T, cfg GRPCConfig) *testServer {
	t.Helper()
	stor, err := storage.NewStorage(t.TempDir(), true)
	if err != nil {
		t.Fatalf("NewStorage: %v", err)
	}
	grpcListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen grpc: %v", err)
	}
	adminListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen admin: %v", err)
	}
	grpcPort := grpcListener.Addr().(*net.TCPAddr).Port
	adminPort := adminListener.Addr().(*net.TCPAddr).Port

	grpcSrv, err := NewGRPCServer(grpcPort, stor, cfg)
	if err != nil {
		t.Fatalf("NewGRPCServer: %v", err)
	}
	adminSrv := NewAdminServer(AdminConfig{
		AdminPort:  adminPort,
		GRPCPort:   grpcPort,
		PID:        os.Getpid(),
		Storage:    stor,
		Listener:   cfg.Listener(),
		ShutdownCh: make(chan struct{}, 1),
	})

	var wg sync.WaitGroup
	wg.Go(func() { _ = grpcSrv.Serve(grpcListener) })
	wg.Go(func() { _ = adminSrv.Serve(adminListener) })
	t.Cleanup(func() {
		grpcSrv.Stop()
		_ = adminSrv.Shutdown(context.Background())
		wg.Wait()
	})
	return &testServer{addr: grpcListener.Addr().String(), adminPort: adminPort, storage: stor}
}

// dial connects to ts with creds; t's cleanup closes the connection.
func (ts *testServer) dial(t *testing.T, creds credentials.TransportCredentials) *grpc.ClientConn {
	t.Helper()
	conn, err := grpc.NewClient(ts.addr, grpc.WithTransportCredentials(creds))
	if err != nil {
		t.Fatalf("grpc.NewClient: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

// exportTrace sends one empty trace export over conn.
func exportTrace(ctx context.Context, conn *grpc.ClientConn, opts ...grpc.CallOption) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, err := coltracepb.NewTraceServiceClient(conn).Export(ctx, &coltracepb.ExportTraceServiceRequest{
		ResourceSpans: []*tracepb.ResourceSpans{{}},
	}, opts...)
	return err
}

// storedMeta is the part of _mock_meta the tests assert on.
type storedMeta struct {
	Headers     map[string]any   `json:"headers"`
	Compression string           `json:"compression"`
	TLS         *storage.TLSMeta `json:"tls"`
}

// traceMetas returns the _mock_meta of every stored trace record.
func (ts *testServer) traceMetas(t *testing.T) []storedMeta {
	t.Helper()
	records, err := ts.storage.ReadRecords("traces", 0)
	if err != nil {
		t.Fatalf("ReadRecords: %v", err)
	}
	metas := make([]storedMeta, 0, len(records))
	for _, rec := range records {
		var wrapper struct {
			Meta storedMeta `json:"_mock_meta"`
		}
		if err := json.Unmarshal(rec, &wrapper); err != nil {
			t.Fatalf("unmarshal record: %v", err)
		}
		metas = append(metas, wrapper.Meta)
	}
	return metas
}

// clientTLS returns client credentials that trust ca and present the given
// certificate files, if any. The certificate is sent even when its issuer is
// not among the CAs the server asks for (crypto/tls would otherwise send
// none), so the server's verification is what the test exercises.
func clientTLS(t *testing.T, ca *testCA, certFile, keyFile string) credentials.TransportCredentials {
	t.Helper()
	cfg := &tls.Config{
		RootCAs:    ca.pool(),
		ServerName: "localhost",
		MinVersion: tls.VersionTLS12,
	}
	if certFile != "" {
		cert, err := tls.LoadX509KeyPair(certFile, keyFile)
		if err != nil {
			t.Fatalf("loading client cert: %v", err)
		}
		cfg.GetClientCertificate = func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
			return &cert, nil
		}
	}
	return credentials.NewTLS(cfg)
}

func TestTLSRoundTrip(t *testing.T) {
	ca := newTestCA(t, "server-ca")
	certFile, keyFile := ca.serverCert(t)
	ts := startTestServer(t, GRPCConfig{TLS: TLSConfig{CertFile: certFile, KeyFile: keyFile}})

	if err := exportTrace(t.Context(), ts.dial(t, clientTLS(t, ca, "", ""))); err != nil {
		t.Fatalf("export over tls: %v", err)
	}

	metas := ts.traceMetas(t)
	if len(metas) != 1 {
		t.Fatalf("stored %d records, want 1", len(metas))
	}
	got := metas[0].TLS
	if got == nil {
		t.Fatal("_mock_meta.tls missing on a tls request")
	}
	if got.Version == "" || got.Cipher == "" || got.ServerName != "localhost" {
		t.Errorf("tls meta = %+v, want version, cipher and server name localhost", got)
	}
	if got.ClientCN != "" || len(got.ClientSANs) != 0 {
		t.Errorf("tls meta has a client identity without mtls: %+v", got)
	}

	st, err := GetStatus(t.Context(), ts.adminPort)
	if err != nil {
		t.Fatalf("GetStatus: %v", err)
	}
	if !st.Listener.TLS || st.Listener.MTLS {
		t.Errorf("status listener = %+v, want tls on and mtls off", st.Listener)
	}
}

func TestPlaintextHasNoTLSMeta(t *testing.T) {
	ts := startTestServer(t, GRPCConfig{})
	if err := exportTrace(t.Context(), ts.dial(t, insecure.NewCredentials())); err != nil {
		t.Fatalf("export: %v", err)
	}
	metas := ts.traceMetas(t)
	if len(metas) != 1 || metas[0].TLS != nil {
		t.Fatalf("metas = %+v, want one record without tls", metas)
	}
}

func TestMTLS(t *testing.T) {
	ca := newTestCA(t, "norca-ca")
	serverCert, serverKey := ca.serverCert(t)
	spiffe, err := url.Parse("spiffe://norca.test/agent")
	if err != nil {
		t.Fatal(err)
	}
	clientCert, clientKey := ca.issue(t, leafSpec{
		cn:    "norca-agent",
		dns:   []string{"agent.norca.test"},
		uris:  []*url.URL{spiffe},
		usage: x509.ExtKeyUsageClientAuth,
	})
	otherCA := newTestCA(t, "other-ca")
	strangerCert, strangerKey := otherCA.issue(t, leafSpec{cn: "stranger", usage: x509.ExtKeyUsageClientAuth})

	tests := []struct {
		name       string
		clientAuth ClientAuth
		certFile   string
		keyFile    string
		wantOK     bool
		wantCN     string
	}{
		{name: "require accepts a good client cert", certFile: clientCert, keyFile: clientKey, wantOK: true, wantCN: "norca-agent"},
		{name: "require rejects a client without cert"},
		{name: "require rejects a cert from another ca", certFile: strangerCert, keyFile: strangerKey},
		{name: "verify if given accepts a client without cert", clientAuth: ClientAuthVerifyIfGiven, wantOK: true},
		{name: "verify if given records a good client cert", clientAuth: ClientAuthVerifyIfGiven, certFile: clientCert, keyFile: clientKey, wantOK: true, wantCN: "norca-agent"},
		{name: "verify if given rejects a cert from another ca", clientAuth: ClientAuthVerifyIfGiven, certFile: strangerCert, keyFile: strangerKey},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ts := startTestServer(t, GRPCConfig{TLS: TLSConfig{
				CertFile:     serverCert,
				KeyFile:      serverKey,
				ClientCAFile: ca.file,
				ClientAuth:   tt.clientAuth,
			}})

			err := exportTrace(t.Context(), ts.dial(t, clientTLS(t, ca, tt.certFile, tt.keyFile)))
			metas := ts.traceMetas(t)
			if !tt.wantOK {
				if err == nil {
					t.Fatal("export succeeded, want a failed handshake")
				}
				if code := status.Code(err); code != codes.Unavailable {
					t.Errorf("status code = %v, want Unavailable (err: %v)", code, err)
				}
				if len(metas) != 0 {
					t.Fatalf("stored %d records from a rejected client", len(metas))
				}
				return
			}

			if err != nil {
				t.Fatalf("export: %v", err)
			}
			if len(metas) != 1 || metas[0].TLS == nil {
				t.Fatalf("metas = %+v, want one tls record", metas)
			}
			got := metas[0].TLS
			if got.ClientCN != tt.wantCN {
				t.Errorf("client_cn = %q, want %q", got.ClientCN, tt.wantCN)
			}
			if tt.wantCN != "" {
				expectedSANs := []string{"DNS:agent.norca.test", "URI:spiffe://norca.test/agent"}
				if !slices.Equal(got.ClientSANs, expectedSANs) {
					t.Errorf("client_sans = %q, want %q", got.ClientSANs, expectedSANs)
				}
			}
		})
	}
}

func TestGzipCompressionRecorded(t *testing.T) {
	ts := startTestServer(t, GRPCConfig{})
	conn := ts.dial(t, insecure.NewCredentials())

	if err := exportTrace(t.Context(), conn, grpc.UseCompressor(gzip.Name)); err != nil {
		t.Fatalf("gzip export: %v", err)
	}
	if err := exportTrace(t.Context(), conn); err != nil {
		t.Fatalf("plain export: %v", err)
	}

	metas := ts.traceMetas(t)
	if len(metas) != 2 {
		t.Fatalf("stored %d records, want 2", len(metas))
	}
	if metas[0].Compression != "gzip" {
		t.Errorf("first record compression = %q, want gzip", metas[0].Compression)
	}
	if metas[1].Compression != "identity" {
		t.Errorf("second record compression = %q, want identity", metas[1].Compression)
	}
}

// syncBuffer is a bytes.Buffer safe for the server's logging goroutines.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestRequiredHeaders(t *testing.T) {
	var required []RequiredHeader
	for _, arg := range []string{"Authorization=Bearer s3cret", "X-Tenant=acme"} {
		h, err := ParseRequiredHeader(arg)
		if err != nil {
			t.Fatal(err)
		}
		required = append(required, h)
	}
	var logs syncBuffer
	ts := startTestServer(t, GRPCConfig{
		RequiredHeaders: required,
		Logger:          slog.New(slog.NewTextHandler(&logs, nil)),
	})
	conn := ts.dial(t, insecure.NewCredentials())

	rejected := []struct {
		name  string
		pairs []string
	}{
		{name: "no headers"},
		{name: "wrong token", pairs: []string{"authorization", "Bearer wrong-value", "x-tenant", "acme"}},
		{name: "missing tenant", pairs: []string{"authorization", "Bearer s3cret"}},
	}
	for _, tt := range rejected {
		t.Run(tt.name, func(t *testing.T) {
			ctx := metadata.AppendToOutgoingContext(t.Context(), tt.pairs...)
			err := exportTrace(ctx, conn)
			if code := status.Code(err); code != codes.Unauthenticated {
				t.Fatalf("status code = %v, want Unauthenticated (err: %v)", code, err)
			}
			if strings.Contains(err.Error(), "wrong-value") || strings.Contains(err.Error(), "s3cret") {
				t.Errorf("error leaks a header value: %v", err)
			}
		})
	}
	if n := len(ts.traceMetas(t)); n != 0 {
		t.Fatalf("stored %d rejected records, want 0", n)
	}

	ctx := metadata.AppendToOutgoingContext(t.Context(), "authorization", "Bearer s3cret", "x-tenant", "acme")
	if err := exportTrace(ctx, conn); err != nil {
		t.Fatalf("export with required headers: %v", err)
	}
	metas := ts.traceMetas(t)
	if len(metas) != 1 {
		t.Fatalf("stored %d records, want 1", len(metas))
	}
	// The stored record keeps the value unredacted: tests may assert on it.
	if got := metas[0].Headers["authorization"]; got != "Bearer s3cret" {
		t.Errorf("stored authorization = %v, want the unredacted value", got)
	}

	st, err := GetStatus(t.Context(), ts.adminPort)
	if err != nil {
		t.Fatalf("GetStatus: %v", err)
	}
	if st.Stats.RejectedCount != int64(len(rejected)) || st.Stats.TracesCount != 1 {
		t.Errorf("stats = %+v, want %d rejected and 1 trace", st.Stats, len(rejected))
	}
	if expected := []string{"authorization", "x-tenant"}; !slices.Equal(st.Listener.RequiredHeaderKeys, expected) {
		t.Errorf("status required_header_keys = %q, want %q", st.Listener.RequiredHeaderKeys, expected)
	}

	logged := logs.String()
	if !strings.Contains(logged, "rejected export request") {
		t.Errorf("no rejection logged: %q", logged)
	}
	if strings.Contains(logged, "wrong-value") || strings.Contains(logged, "s3cret") {
		t.Errorf("log leaks a header value: %q", logged)
	}
}
