//go:build btspike

package btspike

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"math"
	"math/big"
	"runtime"
	"runtime/debug"
	"testing"
	"time"

	"github.com/quic-go/quic-go"

	"github.com/lebe-dev/unison/core/bluetooth"
	"github.com/lebe-dev/unison/core/transport"
)

// serverAddress is the destination of the client of a link. The link ignores
// it, but QUIC requires one.
var serverAddress = bluetooth.Addr{ID: "server"}

// certificates holds the TLS configuration of both ends of a link.
type certificates struct {
	server *tls.Config
	client *tls.Config
}

// newCertificates returns a self-signed certificate for the server and a client
// configuration that accepts it. The key is fixed, so the handshake packets have
// the same size in every run. The spike measures the bearer, so it does not run
// the peer authentication of the transport.
func newCertificates(t testing.TB) certificates {
	t.Helper()
	seed := sha256.Sum256([]byte("btspike certificate"))
	key := ed25519.NewKeyFromSeed(seed[:])
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "btspike"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, key.Public(), key)
	if err != nil {
		t.Fatalf("create certificate: %v", err)
	}
	certificate := tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
	return certificates{
		server: &tls.Config{
			Certificates:     []tls.Certificate{certificate},
			MinVersion:       tls.VersionTLS13,
			NextProtos:       []string{transport.ALPN},
			CurvePreferences: []tls.CurveID{tls.X25519MLKEM768},
		},
		client: &tls.Config{
			InsecureSkipVerify: true, //nolint:gosec // The spike measures the bearer, not the identity.
			MinVersion:         tls.VersionTLS13,
			NextProtos:         []string{transport.ALPN},
			CurvePreferences:   []tls.CurveID{tls.X25519MLKEM768},
		},
	}
}

// quicConfig returns the QUIC configuration of both ends. It mirrors the packet
// size and the stream limits of the transport.
func quicConfig() *quic.Config {
	return &quic.Config{
		HandshakeIdleTimeout:       transport.HandshakeTimeout,
		MaxIdleTimeout:             transport.IdleTimeout,
		MaxIncomingStreams:         transport.MaxIncomingStreams,
		MaxIncomingUniStreams:      transport.MaxIncomingUniStreams,
		InitialPacketSize:          transport.MinPacketSize,
		DisablePathMTUDiscovery:    true,
		MaxStreamReceiveWindow:     2 << 20,
		MaxConnectionReceiveWindow: 8 << 20,
	}
}

// fixedPayload returns the fixed payload of size bytes. The pattern is
// deterministic, so two runs transfer the same bytes.
func fixedPayload(t testing.TB, size int) []byte {
	t.Helper()
	payload := make([]byte, size)
	block := sha256.Sum256([]byte("btspike payload"))
	for offset := 0; offset < size; {
		block = sha256.Sum256(block[:])
		offset += copy(payload[offset:], block[:])
	}
	return payload
}

// milliseconds formats a duration as milliseconds with microsecond precision.
func milliseconds(d time.Duration) float64 {
	return math.Round(float64(d)/float64(time.Millisecond)*1000) / 1000
}

// throughputKiBS returns the throughput of bytes over d in KiB per second.
func throughputKiBS(bytes int, d time.Duration) float64 {
	if d <= 0 {
		return 0
	}
	return math.Round(float64(bytes)/1024/d.Seconds()*1000) / 1000
}

// nearestRank returns the value of the sorted samples at the given percentile.
func nearestRank(sorted []time.Duration, percent int) time.Duration {
	rank := (percent*len(sorted) + 99) / 100
	rank = min(max(rank, 1), len(sorted))
	return sorted[rank-1]
}

// environment describes the host that produces the numbers.
func environment() Environment {
	env := Environment{
		GoVersion: runtime.Version(),
		GOOS:      runtime.GOOS,
		GOARCH:    runtime.GOARCH,
		QUICGo:    "unknown",
	}
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return env
	}
	for _, dep := range info.Deps {
		if dep.Path == "github.com/quic-go/quic-go" {
			env.QUICGo = dep.Version
			break
		}
	}
	return env
}
