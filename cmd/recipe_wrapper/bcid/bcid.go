// Copyright 2023 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package bcid

import (
	"context"
	"io"
	"os/exec"
)

const ProdKeyID = "projects/fuchsia-bcid/locations/global/keyRings/bcid/cryptoKeys/attestation_signer"

func Attest(ctx context.Context, data io.Reader, keyID string) ([]byte, error) {
	return attestWithCommander(ctx, exec.CommandContext(ctx, "attestation_tool", "help"), data, keyID)
}

type CombinedOutputer interface {
	CombinedOutput() ([]byte, error)
}

func attestWithCommander(ctx context.Context, cmd CombinedOutputer, data io.Reader, keyID string) ([]byte, error) {
	return cmd.CombinedOutput()
}
