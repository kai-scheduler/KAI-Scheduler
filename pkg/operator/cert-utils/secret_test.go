// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package generate_test

import (
	"crypto/x509"
	"encoding/pem"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	generate "github.com/kai-scheduler/KAI-scheduler/pkg/operator/cert-utils"
)

var _ = Describe("EnsureTLSData", func() {
	const dnsName = "admission.kai-scheduler.svc"

	parseCert := func(certPEM []byte) *x509.Certificate {
		block, _ := pem.Decode(certPEM)
		Expect(block).ToNot(BeNil())
		cert, err := x509.ParseCertificate(block.Bytes)
		Expect(err).ToNot(HaveOccurred())
		return cert
	}

	It("generates a certificate when the secret data is empty", func() {
		data, err := generate.EnsureTLSData(nil, dnsName)
		Expect(err).ToNot(HaveOccurred())
		Expect(data).To(HaveKey(generate.CertKey))
		Expect(data).To(HaveKey(generate.KeyKey))
		Expect(generate.TLSUsable(data[generate.CertKey], data[generate.KeyKey], dnsName)).To(BeTrue())
		Expect(parseCert(data[generate.CertKey]).DNSNames).To(ContainElement(dnsName))
	})

	It("keeps a still-valid certificate for the same DNS name", func() {
		cert, key, err := generate.GenerateSelfSignedCert(dnsName, []string{dnsName})
		Expect(err).ToNot(HaveOccurred())
		original := map[string][]byte{
			generate.CertKey: append([]byte(nil), cert...),
			generate.KeyKey:  append([]byte(nil), key...),
		}

		data, err := generate.EnsureTLSData(original, dnsName)
		Expect(err).ToNot(HaveOccurred())
		Expect(data[generate.CertKey]).To(Equal(cert))
		Expect(data[generate.KeyKey]).To(Equal(key))
	})

	It("reissues when the certificate DNS name no longer matches", func() {
		cert, key, err := generate.GenerateSelfSignedCert("old-admission.kai-scheduler.svc", []string{"old-admission.kai-scheduler.svc"})
		Expect(err).ToNot(HaveOccurred())

		data, err := generate.EnsureTLSData(map[string][]byte{
			generate.CertKey: cert,
			generate.KeyKey:  key,
		}, dnsName)
		Expect(err).ToNot(HaveOccurred())
		Expect(data[generate.CertKey]).ToNot(Equal(cert))
		Expect(parseCert(data[generate.CertKey]).VerifyHostname(dnsName)).To(Succeed())
	})

	It("reissues when the certificate is expired", func() {
		now := time.Now()
		cert, key, err := generate.GenerateSelfSignedCertWithValidity(
			dnsName, []string{dnsName}, now.Add(-2*time.Hour), now.Add(-time.Hour),
		)
		Expect(err).ToNot(HaveOccurred())

		data, err := generate.EnsureTLSData(map[string][]byte{
			generate.CertKey: cert,
			generate.KeyKey:  key,
		}, dnsName)
		Expect(err).ToNot(HaveOccurred())
		Expect(data[generate.CertKey]).ToNot(Equal(cert))
		Expect(generate.TLSUsable(data[generate.CertKey], data[generate.KeyKey], dnsName)).To(BeTrue())
	})

	It("reissues when the private key is missing", func() {
		cert, _, err := generate.GenerateSelfSignedCert(dnsName, []string{dnsName})
		Expect(err).ToNot(HaveOccurred())

		data, err := generate.EnsureTLSData(map[string][]byte{
			generate.CertKey: cert,
		}, dnsName)
		Expect(err).ToNot(HaveOccurred())
		Expect(data[generate.CertKey]).ToNot(Equal(cert))
		Expect(data).To(HaveKey(generate.KeyKey))
		Expect(generate.TLSUsable(data[generate.CertKey], data[generate.KeyKey], dnsName)).To(BeTrue())
	})

	It("reissues when the private key does not match the certificate", func() {
		cert, _, err := generate.GenerateSelfSignedCert(dnsName, []string{dnsName})
		Expect(err).ToNot(HaveOccurred())
		_, otherKey, err := generate.GenerateSelfSignedCert(dnsName, []string{dnsName})
		Expect(err).ToNot(HaveOccurred())

		data, err := generate.EnsureTLSData(map[string][]byte{
			generate.CertKey: cert,
			generate.KeyKey:  otherKey,
		}, dnsName)
		Expect(err).ToNot(HaveOccurred())
		Expect(data[generate.CertKey]).ToNot(Equal(cert))
		Expect(generate.TLSUsable(data[generate.CertKey], data[generate.KeyKey], dnsName)).To(BeTrue())
	})

	It("reissues when the certificate PEM is corrupt", func() {
		_, key, err := generate.GenerateSelfSignedCert(dnsName, []string{dnsName})
		Expect(err).ToNot(HaveOccurred())

		data, err := generate.EnsureTLSData(map[string][]byte{
			generate.CertKey: []byte("not-a-certificate"),
			generate.KeyKey:  key,
		}, dnsName)
		Expect(err).ToNot(HaveOccurred())
		Expect(generate.TLSUsable(data[generate.CertKey], data[generate.KeyKey], dnsName)).To(BeTrue())
	})
})
