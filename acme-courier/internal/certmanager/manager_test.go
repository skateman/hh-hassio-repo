package certmanager

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"log/slog"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/miekg/dns"

	"github.com/skateman/hh-hassio-repo/acme-courier/internal/config"
)

type recordingRestarter struct {
	slugs []string
}

func (r *recordingRestarter) Restart(_ context.Context, slug string) error {
	r.slugs = append(r.slugs, slug)
	return nil
}

func TestShouldRenew(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 9, 27, 12, 0, 0, 0, time.UTC)
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	certificate := &x509.Certificate{
		DNSNames:  []string{"example.com", "*.example.com"},
		NotAfter:  now.Add(31 * 24 * time.Hour),
		PublicKey: &key.PublicKey,
	}
	if shouldRenew(certificate, []string{"*.example.com", "example.com"}, config.KeyTypeRSA2048, 30, now) {
		t.Fatal("certificate should not renew")
	}
	if !shouldRenew(certificate, []string{"example.com", "*.example.com"}, config.KeyTypeEC384, 30, now) {
		t.Fatal("certificate should renew when key type changes")
	}
	certificate.NotAfter = now.Add(29 * 24 * time.Hour)
	if !shouldRenew(certificate, []string{"example.com", "*.example.com"}, config.KeyTypeRSA2048, 30, now) {
		t.Fatal("certificate should renew")
	}
}

func TestKeyMatchesAlgorithmAndSize(t *testing.T) {
	t.Parallel()

	p256, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	p384, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	rsa2048, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		key     crypto.PublicKey
		keyType string
		want    bool
	}{
		{&p256.PublicKey, config.KeyTypeEC256, true},
		{&p256.PublicKey, config.KeyTypeEC384, false},
		{&p384.PublicKey, config.KeyTypeEC384, true},
		{&p384.PublicKey, config.KeyTypeRSA2048, false},
		{&rsa2048.PublicKey, config.KeyTypeRSA2048, true},
		{&rsa2048.PublicKey, config.KeyTypeRSA4096, false},
	}
	for _, tc := range cases {
		if got := keyMatches(tc.key, tc.keyType); got != tc.want {
			t.Errorf("keyMatches(%T, %s) = %v, want %v", tc.key, tc.keyType, got, tc.want)
		}
	}
}

func TestCertificateKeyReplacesMismatchedReusableKey(t *testing.T) {
	t.Parallel()

	manager := &Manager{
		storage: t.TempDir(),
		logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	certificate := config.Certificate{
		Name:     "example.com",
		ReuseKey: true,
		KeyType:  config.KeyTypeEC256,
	}

	first, firstPEM, err := manager.certificateKey(certificate)
	if err != nil {
		t.Fatal(err)
	}
	directory := filepath.Join(manager.storage, "live", certificate.Name)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "privkey.pem"), firstPEM, 0o600); err != nil {
		t.Fatal(err)
	}

	reused, _, err := manager.certificateKey(certificate)
	if err != nil {
		t.Fatal(err)
	}
	if !reused.Public().(*ecdsa.PublicKey).Equal(first.Public()) {
		t.Fatal("matching key was not reused")
	}

	certificate.KeyType = config.KeyTypeEC384
	replaced, _, err := manager.certificateKey(certificate)
	if err != nil {
		t.Fatal(err)
	}
	if !keyMatches(replaced.Public(), config.KeyTypeEC384) {
		t.Fatalf("replacement key does not match %s", config.KeyTypeEC384)
	}
}

func TestValidateCertificateFilesRejectsMismatchedKey(t *testing.T) {
	t.Parallel()

	certificateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	otherKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}

	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "example.com"},
		DNSNames:     []string{"example.com"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &certificateKey.PublicKey, certificateKey)
	if err != nil {
		t.Fatal(err)
	}

	files := map[string][]byte{
		"cert.pem": pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		"privkey.pem": pem.EncodeToMemory(&pem.Block{
			Type:  "RSA PRIVATE KEY",
			Bytes: x509.MarshalPKCS1PrivateKey(otherKey),
		}),
	}
	if _, err := validateCertificateFiles(files, []string{"example.com"}); err == nil {
		t.Fatal("expected key mismatch")
	}
}

func TestDeploymentMarkerTracksTargetAndCertificateContent(t *testing.T) {
	t.Parallel()

	manager := &Manager{storage: t.TempDir()}
	target := config.DeployTarget{
		Path:  "/ssl",
		Files: []string{"fullchain.pem", "privkey.pem"},
	}
	files := map[string][]byte{
		"fullchain.pem": []byte("certificate"),
		"privkey.pem":   []byte("private-key"),
	}

	firstPath, firstValue, err := manager.deploymentMarker("example.com", target, files)
	if err != nil {
		t.Fatal(err)
	}
	files["fullchain.pem"] = []byte("renewed-certificate")
	secondPath, secondValue, err := manager.deploymentMarker("example.com", target, files)
	if err != nil {
		t.Fatal(err)
	}

	if firstPath != secondPath {
		t.Fatalf("marker path changed with certificate content: %q != %q", firstPath, secondPath)
	}
	if firstValue == secondValue {
		t.Fatal("marker value did not change with certificate content")
	}
}

func TestQueryTXTServer(t *testing.T) {
	t.Parallel()

	packetConn, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := &dns.Server{
		PacketConn: packetConn,
		Handler: dns.HandlerFunc(func(writer dns.ResponseWriter, request *dns.Msg) {
			response := new(dns.Msg)
			response.SetReply(request)
			response.Authoritative = true
			response.Answer = []dns.RR{&dns.TXT{
				Hdr: dns.RR_Header{
					Name:   request.Question[0].Name,
					Rrtype: dns.TypeTXT,
					Class:  dns.ClassINET,
					Ttl:    120,
				},
				Txt: []string{"expected-token"},
			}}
			_ = writer.WriteMsg(response)
		}),
	}
	go func() {
		_ = server.ActivateAndServe()
	}()
	t.Cleanup(func() {
		_ = server.Shutdown()
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	found, err := queryTXTServer(ctx, packetConn.LocalAddr().String(), "_acme-challenge.example.com", "expected-token")
	if err != nil {
		t.Fatal(err)
	}
	if !found {
		t.Fatal("expected TXT token was not found")
	}

	found, err = queryTXTServer(ctx, packetConn.LocalAddr().String(), "_acme-challenge.example.com", "other-token")
	if err != nil {
		t.Fatal(err)
	}
	if found {
		t.Fatal("unexpected TXT token was found")
	}
}

func TestRestartAppsTracksCertificateRevision(t *testing.T) {
	t.Parallel()

	restarter := &recordingRestarter{}
	manager := &Manager{
		storage:   t.TempDir(),
		restarter: restarter,
		logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	certificate := config.Certificate{
		Name:        "example.com",
		RestartApps: []string{"core_nginx_proxy"},
	}
	files := map[string][]byte{
		"fullchain.pem": []byte("certificate"),
		"privkey.pem":   []byte("private-key"),
	}

	if err := manager.restartApps(context.Background(), certificate, files); err != nil {
		t.Fatal(err)
	}
	if err := manager.restartApps(context.Background(), certificate, files); err != nil {
		t.Fatal(err)
	}
	if len(restarter.slugs) != 1 {
		t.Fatalf("restart calls = %#v", restarter.slugs)
	}

	files["fullchain.pem"] = []byte("renewed-certificate")
	if err := manager.restartApps(context.Background(), certificate, files); err != nil {
		t.Fatal(err)
	}
	if len(restarter.slugs) != 2 {
		t.Fatalf("restart calls after renewal = %#v", restarter.slugs)
	}
}
