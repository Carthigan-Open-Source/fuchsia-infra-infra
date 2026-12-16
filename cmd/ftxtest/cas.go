// Copyright 2023 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.
package main

import (
	"context"
	"fmt"
	"os"

	rbeClient "github.com/bazelbuild/remote-apis-sdks/go/pkg/client"
	"github.com/bazelbuild/remote-apis-sdks/go/pkg/digest"
	"github.com/bazelbuild/remote-apis-sdks/go/pkg/filemetadata"
	"go.chromium.org/luci/auth"
	"go.chromium.org/luci/client/casclient"
)

const (
	casAddr = "remotebuildexecution.googleapis.com:443"
)

type CAS struct {
	client *rbeClient.Client
}

func NewCAS(ctx context.Context, authOpts auth.Options, luciInstance string) (*CAS, error) {
	casInstance := fmt.Sprintf("projects/%s/instances/default_instance", luciInstance)
	client, err := casclient.NewLegacy(ctx, casAddr, casInstance, authOpts, true)
	if err != nil {
		return nil, fmt.Errorf("casclient.NewLegacy: %v", err)
	}
	return &CAS{
		client: client,
	}, nil
}

func (c *CAS) Download(ctx context.Context, hash string, size int64) (string, error) {
	outDir, err := os.MkdirTemp("", "casOut")
	if err != nil {
		return "", fmt.Errorf("os.MkdirTemp: %v", err)
	}
	d := digest.Digest{
		Hash: hash,
		Size: size,
	}
	_, _, err = c.client.DownloadDirectory(ctx, d, outDir, filemetadata.NewNoopCache())
	if err != nil {
		return "", fmt.Errorf("cas DownloadDirectory: %v", err)
	}
	return outDir, nil
}
