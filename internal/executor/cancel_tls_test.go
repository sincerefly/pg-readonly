package executor

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/sincerefly/pg-readonly/internal/config"
)

// The fixture has no query or statement_timeout implementation. It observes
// the actual cancel startup packet on a separately negotiated TLS connection.
func TestCancelRequestTLS(t *testing.T) {
	ca, caKey := cancelCA(t, 1)
	otherCA, otherKey := cancelCA(t, 2)
	valid := cancelCertificate(t, ca, caKey, 3, "127.0.0.1")
	wrongHost := cancelCertificate(t, ca, caKey, 4, "127.0.0.2")
	untrusted := cancelCertificate(t, otherCA, otherKey, 5, "127.0.0.1")
	caPath := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(caPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		cert  *tls.Certificate
		want  string
		abort bool
	}{
		{name: "verified", cert: &valid},
		{name: "executor_cleanup", cert: &valid, abort: true},
		{name: "wrong_hostname", cert: &wrongHost, want: "hostname"},
		{name: "untrusted_issuer", cert: &untrusted, want: "authority"},
		{name: "tls_refused", want: "refused"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.ParseIP("127.0.0.1")})
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			deadline, _ := ctx.Deadline()
			_ = listener.SetDeadline(deadline)
			observed := make(chan cancelObservation, 1)
			go func() { observed <- serveCancelFixture(listener, deadline, valid, tc.cert) }()
			dsn := url.URL{
				Scheme: "postgresql", User: url.UserPassword("fixture", "fixture"),
				Host: listener.Addr().String(), Path: "/fixture",
				RawQuery: url.Values{"sslrootcert": {caPath}}.Encode(),
			}
			cfg, err := config.Parse(dsn.String())
			if err != nil {
				t.Fatal(err)
			}
			c, err := pgconn.ConnectConfig(ctx, cfg)
			if err != nil {
				t.Fatalf("primary TLS connection: %v", err)
			}
			defer c.Close(ctx)
			if tc.abort {
				// Mark the connection busy as it is during a partially read result.
				_ = c.StartPipeline(ctx)
				abort(c)
			} else {
				err = c.CancelRequest(ctx)
			}
			var got cancelObservation
			select {
			case got = <-observed:
			case <-ctx.Done():
				t.Fatal("fixture did not observe cancellation")
			}
			if !got.sslRequested {
				t.Fatalf("cancel connection did not request TLS: %v", got.err)
			}
			if tc.want == "" {
				if err != nil || got.err != nil || !got.handshakeOK || !got.cancelReceived {
					t.Fatalf("verified cancel failed: client=%v fixture=%+v", err, got)
				}
				return
			}
			if err == nil || got.cancelReceived || got.handshakeOK {
				t.Fatalf("unverified cancel was not rejected: client=%v fixture=%+v", err, got)
			}
			switch tc.want {
			case "hostname":
				var hostname x509.HostnameError
				if !errors.As(err, &hostname) {
					t.Fatalf("expected hostname validation failure, got %v", err)
				}
			case "authority":
				var authority x509.UnknownAuthorityError
				if !errors.As(err, &authority) {
					t.Fatalf("expected CA validation failure, got %v", err)
				}
			case "refused":
				if got.err != nil {
					t.Fatalf("unexpected data after TLS refusal: %v", got.err)
				}
			}
		})
	}
}

type cancelObservation struct {
	sslRequested, handshakeOK, cancelReceived bool
	err                                       error
}

func serveCancelFixture(l *net.TCPListener, deadline time.Time, primary tls.Certificate, next *tls.Certificate) (o cancelObservation) {
	initial, err := l.Accept()
	if err != nil {
		o.err = err
		return
	}
	defer initial.Close()
	_ = initial.SetDeadline(deadline)
	b := pgproto3.NewBackend(initial, initial)
	msg, err := b.ReceiveStartupMessage()
	if _, ok := msg.(*pgproto3.SSLRequest); err != nil || !ok {
		o.err = fmt.Errorf("expected primary SSLRequest: %v", err)
		return
	}
	if _, err = initial.Write([]byte("S")); err != nil {
		o.err = err
		return
	}
	secured := tls.Server(initial, &tls.Config{Certificates: []tls.Certificate{primary}, MinVersion: tls.VersionTLS12})
	defer secured.Close()
	if err = secured.Handshake(); err != nil {
		o.err = err
		return
	}
	b = pgproto3.NewBackend(secured, secured)
	msg, err = b.ReceiveStartupMessage()
	if _, ok := msg.(*pgproto3.StartupMessage); err != nil || !ok {
		o.err = fmt.Errorf("expected primary StartupMessage: %v", err)
		return
	}
	key := []byte{10, 20, 30, 40}
	const pid = 12345
	b.Send(&pgproto3.AuthenticationOk{})
	b.Send(&pgproto3.BackendKeyData{ProcessID: pid, SecretKey: key})
	b.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
	if err = b.Flush(); err != nil {
		o.err = err
		return
	}

	// On the second socket, test TLS independently of the established session.
	raw, err := l.Accept()
	if err != nil {
		o.err = err
		return
	}
	defer raw.Close()
	_ = raw.SetDeadline(deadline)
	b = pgproto3.NewBackend(raw, raw)
	msg, err = b.ReceiveStartupMessage()
	if _, ok := msg.(*pgproto3.SSLRequest); err != nil || !ok {
		o.err = fmt.Errorf("expected cancel SSLRequest: %v", err)
		return
	}
	o.sslRequested = true
	if next == nil {
		if _, err = raw.Write([]byte("N")); err != nil {
			o.err = err
			return
		}
		var data [1]byte
		if n, _ := raw.Read(data[:]); n != 0 {
			o.err = errors.New("client sent bytes after TLS refusal")
		}
		return
	}
	if _, err = raw.Write([]byte("S")); err != nil {
		o.err = err
		return
	}
	encrypted := tls.Server(raw, &tls.Config{Certificates: []tls.Certificate{*next}, MinVersion: tls.VersionTLS12})
	defer encrypted.Close()
	if err = encrypted.Handshake(); err != nil {
		o.err = err
		return
	}
	o.handshakeOK = true
	b = pgproto3.NewBackend(encrypted, encrypted)
	msg, err = b.ReceiveStartupMessage()
	if err != nil {
		o.err = err
		return
	}
	request, ok := msg.(*pgproto3.CancelRequest)
	if !ok || request.ProcessID != pid || !bytes.Equal(request.SecretKey, key) {
		o.err = errors.New("unexpected cancel request")
		return
	}
	o.cancelReceived = true
	return
}

func cancelCA(t *testing.T, serial int64) (*x509.Certificate, *ecdsa.PrivateKey) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(serial), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	ca, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return ca, key
}

func cancelCertificate(t *testing.T, ca *x509.Certificate, caKey *ecdsa.PrivateKey, serial int64, ip string) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(serial), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IPAddresses: []net.IP{net.ParseIP(ip)}, KeyUsage: x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, ca, &key.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}
