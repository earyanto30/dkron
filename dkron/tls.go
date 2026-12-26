package dkron

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"os"
	"time"
)

// tlsServerName must be a DNS name of the certificate of every node. The addresses
// of the nodes are not verified, because they are often dynamic.
const tlsServerName = "dkron"

// tlsExpiryWarning is how long before the end of the certificate the node starts to warn.
const tlsExpiryWarning = 30 * 24 * time.Hour

// LoadTLSConfig returns the configuration of the connections between nodes. Both sides
// need a certificate signed by the CA.
func LoadTLSConfig(caFile, certFile, keyFile string) (*tls.Config, error) {
	if caFile == "" || certFile == "" || keyFile == "" {
		return nil, errors.New("tls-ca-file, tls-cert-file and tls-key-file must be set together")
	}
	ca, err := os.ReadFile(caFile)
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(ca) {
		return nil, fmt.Errorf("no certificates found in %s", caFile)
	}
	cert, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, err
	}
	return &tls.Config{
		Certificates: []tls.Certificate{cert},
		RootCAs:      pool,
		ClientCAs:    pool,
		ClientAuth:   tls.RequireAndVerifyClientCert,
		ServerName:   tlsServerName,
		NextProtos:   []string{"h2"}, // required by gRPC
		MinVersion:   tls.VersionTLS12,
	}, nil
}

// setupTLS loads the certificates in the configuration, if any.
func (a *Agent) setupTLS() error {
	if a.TLSConfig != nil || a.config.TLSCAFile == "" && a.config.TLSCertFile == "" && a.config.TLSKeyFile == "" {
		return nil
	}
	config, err := LoadTLSConfig(a.config.TLSCAFile, a.config.TLSCertFile, a.config.TLSKeyFile)
	if err != nil {
		return fmt.Errorf("agent: invalid TLS configuration: %w", err)
	}
	cert, err := x509.ParseCertificate(config.Certificates[0].Certificate[0])
	if err != nil {
		return fmt.Errorf("agent: invalid TLS certificate: %w", err)
	}
	if err := cert.VerifyHostname(tlsServerName); err != nil {
		return fmt.Errorf("agent: invalid TLS certificate: %w", err)
	}
	if time.Until(cert.NotAfter) < tlsExpiryWarning {
		a.logger.WithField("expires", cert.NotAfter).Warn("agent: Renew the TLS certificate, the node can't connect once it expires")
	}
	a.TLSConfig = config
	return nil
}
