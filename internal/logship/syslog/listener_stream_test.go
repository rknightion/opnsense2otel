package syslog

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// readDeadlineGate delays an ordinary deadline refresh at the socket boundary.
// The connection still uses a real TCP socket and the standard TLS wrapper.
type readDeadlineGate struct {
	net.Conn
	refresh, interrupted, resume chan struct{}
	refreshOnce, interruptOnce   sync.Once
}

func (c *readDeadlineGate) SetReadDeadline(deadline time.Time) error {
	if deadline.After(time.Now()) {
		c.refreshOnce.Do(func() { close(c.refresh); <-c.resume })
		return c.Conn.SetReadDeadline(deadline)
	}
	err := c.Conn.SetReadDeadline(deadline)
	c.interruptOnce.Do(func() { close(c.interrupted) })
	return err
}

type gatedReadListener struct {
	net.Listener
	refresh, interrupted, resume chan struct{}
}

func (l gatedReadListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &readDeadlineGate{Conn: conn, refresh: l.refresh, interrupted: l.interrupted, resume: l.resume}, nil
}

func TestListenerStreamShutdownDuringReadDeadlineRefresh(t *testing.T) {
	const bound = 3 * time.Second
	cert, _, srvCert := selfSignedCert(t, "syslog-server")
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	serverTLS := &tls.Config{Certificates: []tls.Certificate{srvCert}, MinVersion: tls.VersionTLS12}

	raw, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	gate := gatedReadListener{Listener: raw, refresh: make(chan struct{}), interrupted: make(chan struct{}), resume: make(chan struct{})}
	resume := sync.OnceFunc(func() { close(gate.resume) })
	defer resume()

	reg := prometheus.NewRegistry()
	l := NewListener(Config{TLSAddr: raw.Addr().String(), TLSConfig: serverTLS, MaxConns: 1, Registerer: reg}, func([]byte, netip.Addr) {}, nil, testLogger())
	l.tlsLn = tls.NewListener(gate, serverTLS)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); l.Run(ctx) }()
	t.Cleanup(func() {
		select {
		case <-done:
		case <-time.After(bound):
			t.Error("Run did not finish during cleanup")
		}
	})

	conn, err := tls.DialWithDialer(&net.Dialer{Timeout: bound}, "tcp", l.TLSAddr(), &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12})
	if err != nil {
		t.Fatalf("handshake: %v", err)
	}
	defer func() { _ = conn.Close() }()
	select {
	case <-gate.refresh:
	case <-time.After(bound):
		t.Fatal("authenticated connection did not reach the decoder")
	}
	awaitGauge(t, reg, connSlotsInUseName, "tls", 1)

	cancel()
	closeResults := make(chan error, 2)
	for range cap(closeResults) {
		go func() { closeResults <- l.Close() }()
	}
	select {
	case <-gate.interrupted:
	case <-time.After(bound):
		t.Fatal("shutdown did not interrupt the connection read")
	}
	// Let the refresh race ahead of the next read only after shutdown set its
	// deadline. The peer stays silent and connected until the listener returns.
	resume()
	for range cap(closeResults) {
		select {
		case err := <-closeResults:
			if err != nil {
				t.Fatalf("Close: %v", err)
			}
		case <-time.After(bound):
			t.Fatal("Close waited for a silent peer after shutdown interrupted its read")
		}
	}
	if got, ok := gaugeValue(t, reg, connSlotsInUseName, "tls"); !ok || got != 0 {
		t.Fatalf("TLS slot gauge after Close = %v (present=%v), want 0", got, ok)
	}
}

func TestListenerStreamReadFailureReleasesSlot(t *testing.T) {
	const bound = 3 * time.Second
	cert, _, srvCert := selfSignedCert(t, "syslog-server")
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	clientTLS := &tls.Config{RootCAs: pool, ServerName: "127.0.0.1", MinVersion: tls.VersionTLS12}
	serverTLS := &tls.Config{Certificates: []tls.Certificate{srvCert}, MinVersion: tls.VersionTLS12}

	for _, transport := range []string{"tcp", "tls"} {
		t.Run(transport, func(t *testing.T) {
			reg := prometheus.NewRegistry()
			c := newCollector()
			l := startListener(t, Config{TCPAddr: "127.0.0.1:0", TLSAddr: "127.0.0.1:0", TLSConfig: serverTLS, MaxConns: 1, Registerer: reg}, c.handle, nil)
			addr := l.TCPAddr()
			if transport == "tls" {
				addr = l.TLSAddr()
			}
			dial := func() (*net.TCPConn, net.Conn) {
				t.Helper()
				conn, err := net.DialTimeout("tcp", addr, bound)
				if err != nil {
					t.Fatalf("dial: %v", err)
				}
				t.Cleanup(func() { _ = conn.Close() })
				if err := conn.SetDeadline(time.Now().Add(bound)); err != nil {
					t.Fatalf("set test deadline: %v", err)
				}
				raw := conn.(*net.TCPConn)
				if transport == "tls" {
					tc := tls.Client(conn, clientTLS)
					if err := tc.Handshake(); err != nil {
						t.Fatalf("handshake: %v", err)
					}
					conn = tc
				}
				return raw, conn
			}
			checkFrame := func(conn net.Conn) {
				t.Helper()
				if _, err := conn.Write([]byte("10 <134>ready")); err != nil {
					t.Fatalf("write frame: %v", err)
				}
				if got := c.await(t, bound); got != "<134>ready" {
					t.Fatalf("decoded frame = %q, want <134>ready", got)
				}
			}

			raw, first := dial()
			checkFrame(first)
			awaitGauge(t, reg, connSlotsInUseName, transport, 1)
			// Abort the underlying socket without EOF or a TLS close-notify.
			if err := raw.SetLinger(0); err != nil {
				t.Fatalf("set abortive close: %v", err)
			}
			if err := raw.Close(); err != nil {
				t.Fatalf("reset peer: %v", err)
			}
			awaitGauge(t, reg, connSlotsInUseName, transport, 0)

			_, replacement := dial()
			checkFrame(replacement)
		})
	}
}
