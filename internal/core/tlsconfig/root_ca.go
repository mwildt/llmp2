package tlsconfig

import (
	"crypto/x509"
	"fmt"
	"os"
)

func LoadRootCAs(caFiles ...string) (*x509.CertPool, error) {
	configured := false
	for _, caFile := range caFiles {
		if caFile != "" {
			configured = true
			break
		}
	}
	if !configured {
		return nil, nil
	}
	pool, err := x509.SystemCertPool()
	if err != nil {
		return nil, fmt.Errorf("load system root CAs: %w", err)
	}
	for _, caFile := range caFiles {
		if caFile == "" {
			continue
		}
		certPEM, err := os.ReadFile(caFile)
		if err != nil {
			return nil, fmt.Errorf("read root CA file %q: %w", caFile, err)
		}
		if !pool.AppendCertsFromPEM(certPEM) {
			return nil, fmt.Errorf("root CA file %q contains no certificates", caFile)
		}
	}
	return pool, nil
}
