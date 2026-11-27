package server

import (
	"slices"
	"testing"

	"google.golang.org/grpc/metadata"
)

func TestParseRequiredHeader(t *testing.T) {
	tests := []struct {
		name      string
		input     string
		wantKey   string
		wantValue string
		wantErr   bool
	}{
		{name: "simple", input: "x-tenant=acme", wantKey: "x-tenant", wantValue: "acme"},
		{name: "key is lowercased", input: "Authorization=Bearer abc", wantKey: "authorization", wantValue: "Bearer abc"},
		{name: "value keeps equals signs", input: "x-sig=a=b==", wantKey: "x-sig", wantValue: "a=b=="},
		{name: "value keeps commas", input: "x-list=a,b", wantKey: "x-list", wantValue: "a,b"},
		{name: "empty value", input: "x-flag=", wantKey: "x-flag", wantValue: ""},
		{name: "no equals sign", input: "x-tenant", wantErr: true},
		{name: "empty key", input: "=value", wantErr: true},
		{name: "reserved grpc key", input: "grpc-encoding=gzip", wantErr: true},
		{name: "pseudo header", input: ":authority=localhost", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseRequiredHeader(tt.input)
			if (err != nil) != tt.wantErr {
				t.Fatalf("ParseRequiredHeader(%q) error = %v, wantErr %v", tt.input, err, tt.wantErr)
			}
			if tt.wantErr {
				return
			}
			if got.Key() != tt.wantKey || got.value != tt.wantValue {
				t.Fatalf("ParseRequiredHeader(%q) = %q/%q, want %q/%q", tt.input, got.Key(), got.value, tt.wantKey, tt.wantValue)
			}
		})
	}
}

func TestRequiredHeader_String(t *testing.T) {
	tests := []struct {
		input    string
		expected string
	}{
		{input: "authorization=Bearer abc", expected: "authorization=***"},
		{input: "Proxy-Authorization=Basic xyz", expected: "proxy-authorization=***"},
		{input: "x-api-key=k1", expected: "x-api-key=***"},
		{input: "x-auth-token=t1", expected: "x-auth-token=***"},
		{input: "x-client-secret=s1", expected: "x-client-secret=***"},
		{input: "x-tenant=acme", expected: "x-tenant=acme"},
	}
	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			h, err := ParseRequiredHeader(tt.input)
			if err != nil {
				t.Fatal(err)
			}
			if got := h.String(); got != tt.expected {
				t.Fatalf("String() = %q, want %q", got, tt.expected)
			}
		})
	}
}

func TestHeaderChecker_mismatched(t *testing.T) {
	auth, err := ParseRequiredHeader("Authorization=Bearer s3cret")
	if err != nil {
		t.Fatal(err)
	}
	tenant, err := ParseRequiredHeader("x-tenant=acme")
	if err != nil {
		t.Fatal(err)
	}
	checker := &headerChecker{required: []RequiredHeader{auth, tenant}}

	tests := []struct {
		name     string
		md       metadata.MD
		expected []string
	}{
		{name: "all match", md: metadata.Pairs("authorization", "Bearer s3cret", "x-tenant", "acme"), expected: nil},
		{name: "one of several values matches", md: metadata.Pairs("authorization", "Bearer s3cret", "x-tenant", "other", "x-tenant", "acme"), expected: nil},
		{name: "nil metadata", md: nil, expected: []string{"authorization", "x-tenant"}},
		{name: "wrong value", md: metadata.Pairs("authorization", "Bearer wrong", "x-tenant", "acme"), expected: []string{"authorization"}},
		{name: "value case matters", md: metadata.Pairs("authorization", "bearer s3cret", "x-tenant", "ACME"), expected: []string{"authorization", "x-tenant"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := checker.mismatched(tt.md); !slices.Equal(got, tt.expected) {
				t.Fatalf("mismatched() = %q, want %q", got, tt.expected)
			}
		})
	}
}
