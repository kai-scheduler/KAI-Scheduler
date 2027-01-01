// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package generate

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"time"
)

// EnsureTLSData keeps existing TLS material when it is still usable for dnsName.
// It regenerates the certificate and key when the cert is missing, unparsable,
// expired, not yet valid, issued for a different DNS name, or the private key is
// missing or does not match the certificate.
func EnsureTLSData(data map[string][]byte, dnsName string) (map[string][]byte, error) {
	if data == nil {
		data = map[string][]byte{}
	}
	if TLSUsable(data[CertKey], data[KeyKey], dnsName) {
		return data, nil
	}

	cert, key, err := GenerateSelfSignedCert(dnsName, []string{dnsName})
	if err != nil {
		return nil, err
	}
	data[CertKey] = cert
	data[KeyKey] = key
	return data, nil
}

// TLSUsable reports whether certPEM/keyPEM can serve TLS for dnsName at the current time.
func TLSUsable(certPEM, keyPEM []byte, dnsName string) bool {
	if len(certPEM) == 0 || len(keyPEM) == 0 {
		return false
	}
	if _, err := tls.X509KeyPair(certPEM, keyPEM); err != nil {
		return false
	}

	block, _ := pem.Decode(certPEM)
	if block == nil {
		return false
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return false
	}

	now := time.Now()
	if now.Before(cert.NotBefore) || !now.Before(cert.NotAfter) {
		return false
	}
	return cert.VerifyHostname(dnsName) == nil
}
