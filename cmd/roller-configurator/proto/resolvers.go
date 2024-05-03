// Copyright 2023 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package proto

import (
	"context"
)

func (s *GitSubmodule) Resolve(ctx context.Context, repoRoot string) (map[string]any, error) {
	res, err := ProtoToMap(s)
	if err != nil {
		return nil, err
	}
	res["remote"], err = s.url(ctx, repoRoot)
	if err != nil {
		return nil, err
	}
	res["type"] = "submodule"
	return res, nil
}

func (c *CIPDEnsureFile) Resolve(ctx context.Context, repoRoot string) (map[string]any, error) {
	res, err := ProtoToMap(c)
	if err != nil {
		return nil, err
	}
	res["type"] = "cipd_ensure_file"
	return res, nil
}

func (p *JiriProject) Resolve(ctx context.Context, repoRoot string) (map[string]any, error) {
	me, err := p.manifestEntry(repoRoot)
	if err != nil {
		return nil, err
	}
	res, err := ProtoToMap(p)
	if err != nil {
		return nil, err
	}
	res["remote"] = me.Remote
	res["remote_branch"] = me.RemoteBranch
	res["type"] = "jiri_project"
	return res, nil
}

func (p *JiriPackages) Resolve(ctx context.Context, repoRoot string) (map[string]any, error) {
	if p.Ref == "" {
		p.Ref = "latest"
	}
	res, err := ProtoToMap(p)
	if err != nil {
		return nil, err
	}
	res["type"] = "jiri_packages"
	return res, nil
}
