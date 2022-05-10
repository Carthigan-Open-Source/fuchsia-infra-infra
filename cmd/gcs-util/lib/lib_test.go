// Copyright 2022 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package lib

import (
	"context"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"io/ioutil"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"cloud.google.com/go/storage"

	"go.chromium.org/luci/common/errors"
	"go.chromium.org/luci/common/retry"
	"go.chromium.org/luci/common/retry/transient"

	"go.fuchsia.dev/infra/cmd/gcs-util/types"
)

func TestSign(t *testing.T) {
	dir := t.TempDir()
	var pkey ed25519.PrivateKey
	dataFile := filepath.Join(dir, "data")

	uploads := []types.Upload{{
		Source:      dataFile,
		Destination: "data",
		Signed:      true,
	}}
	actual, err := Sign(uploads, pkey)
	if err != nil {
		t.Errorf("failed to sign uploads: %v", err)
	}
	if !reflect.DeepEqual(actual, uploads) {
		t.Errorf("missing pkey should return unmodified uploads; got %v", actual)
	}

	_, pkey, err = ed25519.GenerateKey(nil)
	if err != nil {
		t.Errorf("failed to generate key: %v", err)
	}
	actual, err = Sign(uploads, pkey)
	if err != nil {
		t.Errorf("failed to sign uploads: %v", err)
	}
	if !reflect.DeepEqual(actual, uploads) {
		t.Errorf("missing data file should return unmodified uploads; got %v", actual)
	}

	err = ioutil.WriteFile(dataFile, []byte("data"), 0o400)
	if err != nil {
		t.Errorf("failed to write data file: %v", err)
	}
	expectedSignature := base64.StdEncoding.EncodeToString(ed25519.Sign(pkey, []byte("data")))
	expected := []types.Upload{{
		Source:      dataFile,
		Destination: "data",
		Signed:      true,
		Metadata: map[string]string{
			signatureKey: expectedSignature,
		},
	}}
	actual, err = Sign(uploads, pkey)
	if err != nil {
		t.Errorf("failed to sign uploads: %v", err)
	}
	if !reflect.DeepEqual(actual, expected) {
		t.Errorf("expected: %v, actual: %v", expected, actual)
	}
}

func TestPublicKeyUpload(t *testing.T) {
	upload, err := PublicKeyUpload("namespace", []byte{})
	if err == nil {
		t.Errorf("nil public key should err")
	}
	if upload != nil {
		t.Errorf("nil public key should return nil pubkey upload; got: %v", upload)
	}

	expectedPubkey, pkey, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Errorf("failed to generate key: %v", err)
	}

	upload, err = PublicKeyUpload("namespace", pkey.Public().(ed25519.PublicKey))
	if err != nil {
		t.Errorf("failed to derive public key: %v", err)
	}
	if upload == nil || len(upload.Contents) == 0 {
		t.Errorf("got empty pubkey data")
	}
	expectedDest := filepath.Join("namespace", releasePubkeyFilename)
	if upload.Destination != expectedDest {
		t.Errorf("incorrect destination; got: %s, expected: %s", upload.Destination, expectedDest)
	}
	block, _ := pem.Decode(upload.Contents)
	if block.Bytes == nil {
		t.Errorf("failed to decode public key from pem")
	}
	pubkey, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		t.Errorf("failed to parse public key from DER bytes")
	}
	if string(pubkey.(ed25519.PublicKey)) != string(expectedPubkey) {
		t.Errorf("got: %s, expected: %s", string(pubkey.(ed25519.PublicKey)), string(expectedPubkey))
	}
}

func TestRetry(t *testing.T) {
	ctx := context.Background()

	maxRetries := 10 // arbitrary
	policy := transient.Only(func() retry.Iterator {
		return &retry.ExponentialBackoff{
			Limited: retry.Limited{
				Delay:   0 * time.Second,
				Retries: maxRetries,
			},
			Multiplier: 2,
		}
	})

	tests := []struct {
		name             string
		err              error
		expectErr        bool
		expectedAttempts int
	}{
		{
			name:             "pass",
			err:              nil,
			expectErr:        false,
			expectedAttempts: 1,
		},
		{
			name:             "transient error",
			err:              errors.New("something transient"),
			expectErr:        true,
			expectedAttempts: maxRetries + 1,
		},
		{
			name:             "nonexistent bucket",
			err:              storage.ErrBucketNotExist,
			expectErr:        true,
			expectedAttempts: 1,
		},
		{
			name:             "nonexistent object",
			err:              storage.ErrObjectNotExist,
			expectErr:        true,
			expectedAttempts: 1,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var attempts int
			err := retryWithPolicy(ctx, policy, func() error {
				attempts++
				return test.err
			})
			if err != nil && !test.expectErr {
				t.Errorf("Unexpected error from Retry(): %s", err)
			} else if err == nil && test.expectErr {
				t.Errorf("Expected Retry to return an error, but got nil")
			}
			if attempts != test.expectedAttempts {
				t.Errorf("Got %d attempts, expected %d", attempts, test.expectedAttempts)
			}
		})
	}
}
