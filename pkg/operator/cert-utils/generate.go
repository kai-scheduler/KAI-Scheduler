// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package generate

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"time"
)

const (
	// CertKey and KeyKey are the Kubernetes TLS secret data keys.
	CertKey = "tls.crt"
	KeyKey  = "tls.key"
)

// Generate self signed certificate.
func GenerateSelfSignedCert(commonName string, dnsNames []string) (certBytes, keyBytes []byte, err error) {
	now := time.Now()
	return GenerateSelfSignedCertWithValidity(commonName, dnsNames, now, now.AddDate(10, 0, 0))
}

// GenerateSelfSignedCertWithValidity generates a self-signed certificate for the given validity window.
func GenerateSelfSignedCertWithValidity(
	commonName string, dnsNames []string, notBefore, notAfter time.Time,
) (certBytes, keyBytes []byte, err error) {
	// Generate private key
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, nil, err
	}

	// Generate certificate
	unsignedCert := &x509.Certificate{
		SerialNumber: big.NewInt(2019),
		Subject: pkix.Name{
			CommonName: commonName,
		},
		DNSNames: dnsNames,

		NotBefore: notBefore,
		NotAfter:  notAfter,
	}

	// Self sign certificate
	signedCertBytes, err := x509.CreateCertificate(rand.Reader, unsignedCert, unsignedCert, &key.PublicKey, key)
	if err != nil {
		return nil, nil, err
	}

	// Encode certificate
	certBytes = pem.EncodeToMemory(&pem.Block{
		Type:  "CERTIFICATE",
		Bytes: signedCertBytes,
	})

	// Encode private key
	keyBytes = pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(key),
	})

	return
}
