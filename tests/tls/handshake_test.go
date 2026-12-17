// Copyright The Orca Authors
// SPDX-License-Identifier: Apache-2.0

package handshake_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"debug/buildinfo"
	"encoding/pem"
	"go/version"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"
)

// Issue a short-lived loopback certificate. Only the public CA is passed to
// the client. Neither the system trust store nor client groups are changed.
func certificates(t *testing.T) ([]byte, tls.Certificate, tls.Certificate) {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ca := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Test CA"},
		NotBefore:             time.Now().Add(-time.Minute),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	root, err := x509.CreateCertificate(rand.Reader, ca, ca, pub, key)
	if err != nil {
		t.Fatal(err)
	}
	// Use the generated SubjectKeyId as the leaf's AuthorityKeyId.
	ca, err = x509.ParseCertificate(root)
	if err != nil {
		t.Fatal(err)
	}
	leafPub, leafKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leaf := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		NotBefore:    ca.NotBefore,
		NotAfter:     ca.NotAfter,
		IPAddresses:  []net.IP{net.IPv4(127, 0, 0, 1), net.IPv6loopback},
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	issue := func() tls.Certificate {
		der, err := x509.CreateCertificate(rand.Reader, leaf, ca, leafPub, key)
		if err != nil {
			t.Fatal(err)
		}
		return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: leafKey}
	}
	valid := issue()
	leaf.SerialNumber = big.NewInt(3)
	leaf.IPAddresses = []net.IP{net.ParseIP("192.0.2.1")}
	return root, valid, issue()
}

func TestTLSHandshake(t *testing.T) {
	// Keep the suite visible to go vet and linters before a binary is built.
	binary, set := os.LookupEnv("ORK_BIN")
	if !set {
		t.Skip("set ORK_BIN to test a built Linux binary")
	}
	if !filepath.IsAbs(binary) {
		t.Fatal("set ORK_BIN to the absolute path of a Linux ork binary")
	}
	info, err := buildinfo.ReadFile(binary)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("ork built with %s", info.GoVersion)
	if version.Compare(info.GoVersion, "go1.25") < 0 {
		t.Fatal("ork requires Go 1.25 or newer")
	}
	root, cert, wrongHost := certificates(t)
	_, untrusted, _ := certificates(t)
	caFile := filepath.Join(t.TempDir(), "root.pem")
	if err := os.WriteFile(caFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: root}), 0600); err != nil {
		t.Fatal(err)
	}

	const hybrid = tls.X25519MLKEM768
	for _, tc := range []struct {
		name   string
		groups []tls.CurveID
		want   tls.CurveID
		cert   tls.Certificate
	}{
		{"hybrid-only", []tls.CurveID{hybrid}, hybrid, cert},
		{"mixed", []tls.CurveID{hybrid, tls.X25519}, hybrid, cert},
		{"server-defaults", nil, hybrid, cert},
		{"classical-only", []tls.CurveID{tls.X25519}, tls.X25519, cert},
		{"untrusted", []tls.CurveID{hybrid}, 0, untrusted},
		{"wrong-host", []tls.CurveID{hybrid}, 0, wrongHost},
	} {
		t.Run(tc.name, func(t *testing.T) {
			url := startServer(t, tc.cert, tc.groups, tc.want)
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			for _, call := range []struct {
				args []string
				want string
			}{
				{[]string{"agent", "get", "agent-1", "-o", "json"}, "loopback"},
				{[]string{"agent", "sessions", "events", "stream", "--session", "session-1", "--timeout", "5s"}, "evt-1"},
			} {
				cmd := exec.CommandContext(ctx, binary, call.args...)
				cmd.Env = []string{
					"ORCA_REGISTRY_URL=" + url, "ORCA_API_KEY=test-key",
					"SSL_CERT_FILE=" + caFile, "GODEBUG=" + os.Getenv("GODEBUG"),
				}
				output, err := cmd.CombinedOutput()
				if tc.want == 0 {
					reason := "certificate signed by unknown authority"
					if tc.name == "wrong-host" {
						reason = "certificate is valid for"
					}
					if err == nil || !bytes.Contains(output, []byte("x509: "+reason)) {
						t.Fatalf("expected certificate rejection, got %v: %s", err, output)
					}
					continue
				}
				if err != nil || !bytes.Contains(output, []byte(call.want)) {
					t.Fatalf("ork %v: %v: %s", call.args, err, output)
				}
			}
		})
	}
}

// A zero expected group means the client must reject the certificate
// before sending any HTTP request.
func startServer(t *testing.T, cert tls.Certificate, groups []tls.CurveID, want tls.CurveID) string {
	t.Helper()
	// Close each connection so the stream also requires a fresh handshake.
	seen := make(map[string]int)
	var mu sync.Mutex
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		t.Logf("%s %s: %s %s", r.Method, r.URL.Path, tls.VersionName(r.TLS.Version), r.TLS.CurveID)
		if want == 0 || r.TLS.Version != tls.VersionTLS13 || r.TLS.CurveID != want {
			t.Errorf("unexpected handshake, want TLS 1.3 group %v", want)
		}
		if r.Method != "GET" || r.Header.Get("X-Api-Key") != "test-key" {
			t.Error("unexpected method or credentials")
		}
		seen[r.URL.Path]++
		w.Header().Set("Connection", "close")
		var body string
		switch r.URL.Path {
		case "/v1/agents/agent-1":
			w.Header().Set("Content-Type", "application/json")
			body = `{"id":"agent-1","type":"agent","name":"loopback"}`
		case "/v1/sessions/session-1/events/stream":
			w.Header().Set("Content-Type", "text/event-stream")
			body = "event: agent.message\n" +
				`data: {"id":"evt-1","type":"agent.message","processed_at":null,"content":[]}` + "\n\n"
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		if _, err := io.WriteString(w, body); err != nil {
			t.Errorf("write %s response: %v", r.URL.Path, err)
		}
	}))
	srv.TLS = &tls.Config{
		MinVersion:       tls.VersionTLS13,
		MaxVersion:       tls.VersionTLS13,
		CurvePreferences: groups,
		Certificates:     []tls.Certificate{cert},
	}
	// The server can prefer a hybrid even when the client lists
	// X25519 first. Check the offer separately from the result.
	if groups == nil || len(groups) > 1 {
		srv.TLS.GetConfigForClient = func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
			h := slices.Index(hello.SupportedCurves, tls.X25519MLKEM768)
			x := slices.Index(hello.SupportedCurves, tls.X25519)
			t.Logf("ClientHello supported groups: %v", hello.SupportedCurves)
			if h < 0 || x < 0 || h > x {
				t.Errorf("expected hybrid before X25519 in %v", hello.SupportedCurves)
			}
			return nil, nil
		}
	}
	srv.StartTLS()

	t.Cleanup(func() {
		srv.Close()
		mu.Lock()
		defer mu.Unlock()
		if want != 0 && (seen["/v1/agents/agent-1"] != 1 || seen["/v1/sessions/session-1/events/stream"] != 1) {
			t.Fatalf("incomplete or repeated requests: %v", seen)
		}
	})
	return srv.URL
}
