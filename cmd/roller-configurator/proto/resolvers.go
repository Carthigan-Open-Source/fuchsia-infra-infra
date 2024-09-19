// Copyright 2023 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package proto

import (
	"context"
)

// ResolveParams represents additional parameters that get passed into each
// roller type's `Resolve` function.
type ResolveParams struct {
	RepoRoot                    string
	DefaultCheckoutJiriManifest string
}

func (s *GitSubmodule) Resolve(ctx context.Context, params ResolveParams) (map[string]any, error) {
	if s.Ref == "" {
		s.Ref = "refs/heads/main"
	}
	res, err := ProtoToMap(s)
	if err != nil {
		return nil, err
	}
	res["remote"], err = s.url(ctx, params.RepoRoot)
	if err != nil {
		return nil, err
	}
	res["type"] = "submodule"
	return res, nil
}

func (c *CipdPackages) Resolve(ctx context.Context, params ResolveParams) (map[string]any, error) {
	res, err := ProtoToMap(c)
	if err != nil {
		return nil, err
	}
	res["type"] = "cipd_packages"
	return res, nil
}

func (p *JiriProject) Resolve(ctx context.Context, params ResolveParams) (map[string]any, error) {
	me, err := p.manifestEntry(params.RepoRoot)
	if err != nil {
		return nil, err
	}
	res, err := ProtoToMap(p)
	if err != nil {
		return nil, err
	}
	res["remote"] = me.Remote
	res["remote_branch"] = me.RemoteBranch
	res["checkout_manifest"] = params.DefaultCheckoutJiriManifest
	res["type"] = "jiri_project"
	return res, nil
}

func (p *JiriPackages) Resolve(ctx context.Context, params ResolveParams) (map[string]any, error) {
	if p.Ref == "" {
		p.Ref = "latest"
	}
	res, err := ProtoToMap(p)
	if err != nil {
		return nil, err
	}
	res["checkout_manifest"] = params.DefaultCheckoutJiriManifest
	res["type"] = "jiri_packages"
	return res, nil
}
