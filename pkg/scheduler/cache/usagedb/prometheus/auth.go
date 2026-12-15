// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package prometheus

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io/fs"
	"net/http"
	"net/url"
	"strings"

	promapi "github.com/prometheus/client_golang/api"
	promconfig "github.com/prometheus/common/config"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/cache/usagedb/api"
	db "github.com/kai-scheduler/api/usagedb"
)

var (
	errRedirect     = errors.New("usage database redirect refused")
	errUnauthorized = errors.New("usage database returned 401 or 403")
	errCA           = errors.New("usage database CA unavailable or invalid")
)

func newAuthenticatedClient(address string, auth *api.FileAuth) (*http.Client, error) {
	if err := db.ValidateAuthURL(address); err != nil {
		return nil, err
	}
	origin, _ := url.Parse(address)
	if auth.BasicAuth != nil && auth.Authorization != nil {
		return nil, errors.New("basicAuth and authorization are mutually exclusive")
	}
	base, ok := promapi.DefaultRoundTripper.(*http.Transport)
	if !ok {
		return nil, errors.New("expected Prometheus default HTTP transport")
	}
	var rt http.RoundTripper = base.Clone()
	if auth.CAFile != "" {
		// The constructor hashes the initial CA synchronously. Start with an empty
		// trust pool and hash so a missing or invalid file fails only the fetch.
		ca := &caReader{SecretReader: promconfig.NewInlineSecret("")}
		var err error
		rt, err = promconfig.NewTLSRoundTripper(&tls.Config{RootCAs: x509.NewCertPool()}, promconfig.TLSRoundTripperSettings{CA: ca}, func(cfg *tls.Config) (http.RoundTripper, error) {
			tr := base.Clone()
			tr.TLSClientConfig = cfg
			return tr, nil
		})
		if err != nil {
			return nil, errCA
		}
		ca.SecretReader = promconfig.NewFileSecret(auth.CAFile)
		rt = caTransport{rt}
	}
	if b := auth.BasicAuth; b != nil {
		if b.UsernameFile == "" {
			return nil, errors.New("basicAuth.usernameFile is required")
		}
		var password promconfig.SecretReader
		if b.PasswordFile != "" {
			password = promconfig.NewFileSecret(b.PasswordFile)
		}
		rt = promconfig.NewBasicAuthRoundTripper(promconfig.NewFileSecret(b.UsernameFile), password, rt)
	}
	if h := auth.Authorization; h != nil {
		if h.CredentialsFile == "" {
			return nil, errors.New("authorization.credentialsFile is required")
		}
		scheme, err := db.AuthorizationType(h.Type)
		if err != nil {
			return nil, err
		}
		rt = promconfig.NewAuthorizationCredentialsRoundTripper(scheme, promconfig.NewFileSecret(h.CredentialsFile), rt)
	}
	return &http.Client{Transport: statusTransport{rt}, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 || req.URL.Scheme != origin.Scheme || req.URL.Host != origin.Host || req.URL.User != nil {
			return errRedirect
		}
		return nil
	}}, nil
}

type caReader struct{ promconfig.SecretReader }

type caTransport struct{ http.RoundTripper }

func (t caTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := t.RoundTripper.RoundTrip(r)
	// CA reload errors happen before the inner transport returns a response.
	if err != nil && (isFileError(err) || strings.HasPrefix(err.Error(), "unable to use specified CA cert")) {
		return nil, errCA
	}
	return resp, err
}

type statusTransport struct{ http.RoundTripper }

func (t statusTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := t.RoundTripper.RoundTrip(r)
	if err == nil && (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden) {
		_ = resp.Body.Close()
		return nil, errUnauthorized
	}
	return resp, err
}

func isFileError(err error) bool {
	var e *fs.PathError
	return errors.As(err, &e)
}

// FailureReason returns bounded metric labels without exposing URLs or response bodies.
func FailureReason(err error) string {
	var cert *tls.CertificateVerificationError
	var record tls.RecordHeaderError
	switch {
	case errors.Is(err, errUnauthorized):
		return "unauthorized"
	case errors.Is(err, errRedirect):
		return "redirect"
	case errors.Is(err, errCA), errors.As(err, &cert), errors.As(err, &record):
		return "tls"
	case isFileError(err):
		return "credentials"
	default:
		return "other"
	}
}

// net/http includes the request URL in errors, including any userinfo and query.
func safeQueryError(err error) error {
	var requestErr *url.Error
	if errors.As(err, &requestErr) {
		return &url.Error{Op: requestErr.Op, URL: "<redacted>", Err: requestErr.Err}
	}
	return err
}
