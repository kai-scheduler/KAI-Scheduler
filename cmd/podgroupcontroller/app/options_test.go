// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"flag"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestInitOptionsWebhookAddrDefault(t *testing.T) {
	fs := flag.NewFlagSet("podgroupcontroller", flag.ContinueOnError)
	opts := InitOptions(fs)

	require.NoError(t, fs.Parse(nil))
	require.Equal(t, 9443, opts.WebhookPort)
}

func TestInitOptionsWebhookAddrCustom(t *testing.T) {
	fs := flag.NewFlagSet("podgroupcontroller", flag.ContinueOnError)
	opts := InitOptions(fs)

	require.NoError(t, fs.Parse([]string{"--webhook-addr", "10443"}))
	require.Equal(t, 10443, opts.WebhookPort)
}
