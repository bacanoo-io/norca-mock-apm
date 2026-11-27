package server

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/bacanoo-io/norca-mock-apm/pkg/storage"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
)

// redacted replaces a credential-like header value in logs and status output.
const redacted = "***"

// sensitiveKeyParts mark a header key whose value is a credential.
var sensitiveKeyParts = []string{"auth", "token", "key", "secret", "password", "cookie", "credential"}

// RequiredHeader is a metadata key and the exact value every export request
// must carry. Its fields are unexported so that the value only leaves through
// methods that redact it.
type RequiredHeader struct {
	key   string
	value string
}

// ParseRequiredHeader parses a --require-header "key=value" argument. The key
// is matched case-insensitively and the value exactly; the value may contain
// "=" and may be empty.
func ParseRequiredHeader(s string) (RequiredHeader, error) {
	key, value, found := strings.Cut(s, "=")
	if !found {
		return RequiredHeader{}, fmt.Errorf("required header %q: want key=value", s)
	}
	key = strings.ToLower(strings.TrimSpace(key))
	switch {
	case key == "":
		return RequiredHeader{}, errors.New("required header has an empty key")
	case strings.HasPrefix(key, "grpc-"), strings.HasPrefix(key, ":"):
		// gRPC keeps these out of the request metadata, so a check on
		// them would reject every request.
		return RequiredHeader{}, fmt.Errorf("required header %q is reserved by gRPC", key)
	}
	return RequiredHeader{key: key, value: value}, nil
}

// Key returns the lowercase metadata key.
func (h RequiredHeader) Key() string {
	return h.key
}

// String returns "key=value" with a credential-like value redacted.
func (h RequiredHeader) String() string {
	return h.key + "=" + redactHeaderValue(h.key, h.value)
}

// matches reports whether md carries the header's value under its key.
func (h RequiredHeader) matches(md metadata.MD) bool {
	for _, got := range md.Get(h.key) {
		if subtle.ConstantTimeCompare([]byte(got), []byte(h.value)) == 1 {
			return true
		}
	}
	return false
}

// isSensitiveHeader reports whether key names a header whose value is a
// credential, such as authorization, x-api-key or x-auth-token.
func isSensitiveHeader(key string) bool {
	key = strings.ToLower(key)
	for _, part := range sensitiveKeyParts {
		if strings.Contains(key, part) {
			return true
		}
	}
	return false
}

// redactHeaderValue returns value, or a placeholder when key is sensitive.
func redactHeaderValue(key, value string) string {
	if isSensitiveHeader(key) {
		return redacted
	}
	return value
}

// headerChecker rejects export requests that lack a required header.
type headerChecker struct {
	required []RequiredHeader
	storage  *storage.Storage
	logger   *slog.Logger
}

// mismatched returns the keys of the required headers md does not match.
func (c *headerChecker) mismatched(md metadata.MD) []string {
	var keys []string
	for _, h := range c.required {
		if !h.matches(md) {
			keys = append(keys, h.key)
		}
	}
	return keys
}

// unaryInterceptor answers a request that fails the check with
// Unauthenticated before the handler stores it, and counts it as rejected.
func (c *headerChecker) unaryInterceptor(
	ctx context.Context,
	req any,
	info *grpc.UnaryServerInfo,
	handler grpc.UnaryHandler,
) (any, error) {
	md, _ := metadata.FromIncomingContext(ctx)
	keys := c.mismatched(md)
	if len(keys) == 0 {
		return handler(ctx, req)
	}

	c.storage.RecordRejected()
	peerAddr := ""
	if p, ok := peer.FromContext(ctx); ok && p.Addr != nil {
		peerAddr = p.Addr.String()
	}
	// Only the keys are logged: the received values may be credentials.
	c.logger.Warn("rejected export request: required header missing or mismatched",
		"method", info.FullMethod,
		"peer", peerAddr,
		"headers", keys,
	)
	return nil, status.Errorf(codes.Unauthenticated, "missing or mismatched required header(s): %s", strings.Join(keys, ", "))
}
