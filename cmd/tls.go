package cmd

import (
	"os"

	"github.com/distribworks/dkron/v4/dkron"
	"github.com/sirupsen/logrus"
	"github.com/spf13/cobra"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
)

var tlsCAFile, tlsCertFile, tlsKeyFile string

// addTLSFlags adds the flags to call nodes that use TLS. They default to the
// environment variables of the agent, so commands work inside its container.
func addTLSFlags(cmd *cobra.Command) {
	cmd.PersistentFlags().StringVar(&tlsCAFile, "tls-ca-file", os.Getenv("DKRON_TLS_CA_FILE"), "CA certificate of the nodes")
	cmd.PersistentFlags().StringVar(&tlsCertFile, "tls-cert-file", os.Getenv("DKRON_TLS_CERT_FILE"), "Certificate signed by the CA")
	cmd.PersistentFlags().StringVar(&tlsKeyFile, "tls-key-file", os.Getenv("DKRON_TLS_KEY_FILE"), "Private key of the certificate")
}

func newGRPCClient(log *logrus.Entry) (dkron.DkronGRPCClient, error) {
	if tlsCAFile == "" && tlsCertFile == "" && tlsKeyFile == "" {
		return dkron.NewGRPCClient(nil, nil, log), nil
	}
	config, err := dkron.LoadTLSConfig(tlsCAFile, tlsCertFile, tlsKeyFile)
	if err != nil {
		return nil, err
	}
	return dkron.NewGRPCClient(grpc.WithTransportCredentials(credentials.NewTLS(config)), nil, log), nil
}
