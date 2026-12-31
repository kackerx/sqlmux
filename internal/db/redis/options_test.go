package redis

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"io"
	"math/big"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kackerx/sqlmux/internal/db"
)

// A connection is one, with no retries (a write would run twice), no timeout
// on a read (a blocking command is the user's to cancel), the db and the user
// of the URL, a password given over the URL's, and the dialer of an ssh (F16.1).
func TestOptions(t *testing.T) {
	ctx := context.Background()
	opt, err := options(ctx, "redis://ann:fromurl@example.com:6380/3", "")
	if err != nil {
		t.Fatal(err)
	}
	if opt.PoolSize != 1 || opt.MaxRetries != -1 || opt.DialerRetries != 1 || opt.ReadTimeout != -1 || opt.WriteTimeout != -1 || opt.DialTimeout != connectTimeout {
		t.Errorf("one connection, no retries, no read timeout: %+v", opt)
	}
	if opt.DB != 3 || opt.Username != "ann" || opt.Password != "fromurl" || opt.Addr != "example.com:6380" || opt.Dialer != nil {
		t.Errorf("the URL's: %+v", opt)
	}
	if opt, _ = options(ctx, "redis://ann:fromurl@example.com/0", "given"); opt.Password != "given" {
		t.Errorf("the password given wins: %q", opt.Password)
	}
	if _, err := options(ctx, "mysql://x", ""); err == nil {
		t.Error("a URL that is no redis one")
	}
	d := db.Dialer{Dial: func(context.Context, string, string) (net.Conn, error) { return nil, net.ErrClosed }}
	if opt, _ = options(db.WithDialer(ctx, d), "rediss://example.com", ""); opt.Dialer == nil || opt.TLSConfig == nil {
		t.Errorf("through an ssh, and TLS for rediss: %+v", opt)
	}
}

func TestOptionsRedissOverSSHPerformsTLSHandshake(t *testing.T) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "redis.test"},
		DNSNames:     []string{"redis.test"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(cert)

	serverTLS := &tls.Config{
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: priv}},
	}
	ln, err := tls.Listen("tcp", "127.0.0.1:0", serverTLS)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	serverErr := make(chan error, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			serverErr <- err
			return
		}
		defer conn.Close()
		buf := make([]byte, 4)
		if _, err := io.ReadFull(conn, buf); err != nil {
			serverErr <- err
			return
		}
		_, err = conn.Write([]byte("PONG"))
		serverErr <- err
	}()

	var dialedAddr string
	d := db.Dialer{
		Dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
			dialedAddr = addr
			var nd net.Dialer
			return nd.DialContext(ctx, "tcp", ln.Addr().String())
		},
	}

	opt, err := options(db.WithDialer(context.Background(), d), "rediss://redis.test:6380/0", "")
	if err != nil {
		t.Fatal(err)
	}
	opt.TLSConfig.RootCAs = pool

	conn, err := opt.Dialer(context.Background(), "tcp", opt.Addr)
	if err != nil {
		t.Fatalf("rediss over ssh dial failed: %v", err)
	}
	defer conn.Close()

	if dialedAddr != "redis.test:6380" {
		t.Fatalf("expected SSH dialer target redis.test:6380, got %q", dialedAddr)
	}
	if _, ok := conn.(*tls.Conn); !ok {
		t.Fatalf("expected *tls.Conn, got %T", conn)
	}
	if _, err := conn.Write([]byte("PING")); err != nil {
		t.Fatal(err)
	}
	reply := make([]byte, 4)
	if _, err := io.ReadFull(conn, reply); err != nil {
		t.Fatal(err)
	}
	if string(reply) != "PONG" {
		t.Fatalf("got %q, want PONG", reply)
	}
	if err := <-serverErr; err != nil {
		t.Fatalf("server error: %v", err)
	}
}

// A server before 6 is turned away with its version.
func TestCheckVersion(t *testing.T) {
	for _, c := range []struct {
		info string
		ok   bool
	}{
		{"# Server\r\nredis_version:7.4.0\r\nredis_mode:standalone\r\n", true},
		{"redis_version:6.0.0\r\n", true},
		{"redis_version:5.0.7\r\n", false},
		{"redis_version:10.1.0\r\n", true},
		{"nothing", false},
	} {
		if err := checkVersion(c.info); (err == nil) != c.ok || err != nil && !strings.Contains(err.Error(), infoField(c.info, "redis_version")) {
			t.Errorf("%q: %v", c.info, err)
		}
	}
}

// A db of a server is the URL with another path, its query's db gone (F16.1, §5).
func TestWithDB(t *testing.T) {
	for _, c := range []struct{ dsn, n, want string }{
		{"redis://localhost:6379/0", "3", "redis://localhost:6379/3"},
		{"redis://u:p@h/0?db=5&dial_timeout=3s", "7", "redis://u:p@h/7?dial_timeout=3s"},
		{"rediss://h:1", "2", "rediss://h:1/2"},
	} {
		got, err := WithDB(c.dsn, c.n)
		if err != nil || got != c.want {
			t.Errorf("%s %s: %q %v, want %q", c.dsn, c.n, got, err, c.want)
		}
		if opt, err := options(context.Background(), got, ""); err != nil || strconv.Itoa(opt.DB) != c.n {
			t.Errorf("%s: db %d %v", got, opt.DB, err)
		}
	}
	if _, err := WithDB("redis://[::1", "1"); err == nil {
		t.Error("a URL that is no URL")
	}
}
