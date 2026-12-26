package dkron

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
)

// writeTestCerts creates a CA and a node certificate signed by it.
func writeTestCerts(t *testing.T, name string) (ca, cert, key string) {
	dir := t.TempDir()
	write := func(file, kind string, der []byte) string {
		path := filepath.Join(dir, file)
		require.NoError(t, os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der}), 0o600))
		return path
	}
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test CA"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, template, template, &caKey.PublicKey, caKey)
	require.NoError(t, err)
	nodeKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	node := &x509.Certificate{
		SerialNumber: big.NewInt(2), DNSNames: []string{name}, NotBefore: template.NotBefore, NotAfter: template.NotAfter,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
	}
	nodeDER, err := x509.CreateCertificate(rand.Reader, node, template, &nodeKey.PublicKey, caKey)
	require.NoError(t, err)
	keyDER, err := x509.MarshalECPrivateKey(nodeKey)
	require.NoError(t, err)
	return write("ca.crt", "CERTIFICATE", caDER), write("node.crt", "CERTIFICATE", nodeDER), write("node.key", "EC PRIVATE KEY", keyDER)
}

func TestTLSBetweenNodes(t *testing.T) {
	ca, cert, key := writeTestCerts(t, tlsServerName)
	port := getFreePort(t)
	_, a := setupAPITest(t, port, func(c *Config) { c.TLSCAFile, c.TLSCertFile, c.TLSKeyFile = ca, cert, key })
	t.Cleanup(func() { _ = a.Stop() })

	// The API calls the leader through the protected port
	c := &authClient{t: t, base: "http://localhost:" + port}
	c.want(http.StatusCreated, "", "POST", "/v1/jobs", `{"name":"a","schedule":"@manually","executor":"none"}`)
	c.want(http.StatusOK, "", "POST", "/v1/jobs/a/run", "")
	assert.Eventually(t, func() bool {
		return strings.Contains(c.want(200, "", "GET", "/v1/jobs/a/executions", ""), "executor is not present")
	}, 10*time.Second, 100*time.Millisecond)

	peers := func(opt grpc.DialOption) error {
		_, err := NewGRPCClient(opt, nil, getTestLogger()).RaftGetConfiguration(a.advertiseRPCAddr())
		return err
	}
	dial := func(ca, cert, key string) grpc.DialOption {
		config, err := LoadTLSConfig(ca, cert, key)
		require.NoError(t, err)
		return grpc.WithTransportCredentials(credentials.NewTLS(config))
	}
	assert.NoError(t, peers(dial(ca, cert, key)))

	t.Run("refused", func(t *testing.T) {
		t.Run("plain", func(t *testing.T) { t.Parallel(); assert.Error(t, peers(nil)) })
		_, otherCert, otherKey := writeTestCerts(t, tlsServerName)
		// The client trusts the server, so only the server can refuse
		t.Run("other CA", func(t *testing.T) { t.Parallel(); assert.Error(t, peers(dial(ca, otherCert, otherKey))) })
		t.Run("no certificate", func(t *testing.T) {
			t.Parallel()
			config, err := LoadTLSConfig(ca, cert, key)
			require.NoError(t, err)
			config.Certificates = nil
			assert.Error(t, peers(grpc.WithTransportCredentials(credentials.NewTLS(config))))
		})
	})
}

func TestTLSIncompleteConfig(t *testing.T) {
	c := DefaultConfig()
	c.TLSCAFile = "ca.crt"
	assert.ErrorContains(t, NewAgent(c).Start(), "tls-")
}
