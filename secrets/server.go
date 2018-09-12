// Copyright 2018 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.
package secrets

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"log"
	"net/http"
	"strconv"
	"strings"

	"go.chromium.org/luci/lucictx"
)

// A mapping of test name to associated secret.
type testSecrets map[string]string

// Serves the secret associated to a test, where the request's URL is of the
// form "/<secret name>", where <secret name> is the target_name of the
// associated GN secret_spec.
func (secrets testSecrets) serveSecret(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain")
	secretName := strings.TrimPrefix(r.URL.Path, "/")
	secret, ok := secrets[secretName]
	if !ok {
		log.Printf("There is no secret to serve for \"%s\"\n", secretName)
		w.WriteHeader(http.StatusNotFound)
		return
	}
	log.Printf("Serving secret for \"%s\"\n", secretName)
	w.WriteHeader(http.StatusOK)
	w.Write([]byte(secret))
}

// Parses out test secrets serialized in the LUCI_CONTEXT JSON under the
// "secret_bytes" key.
func getSecrets(ctx context.Context) *testSecrets {
	swarming := lucictx.GetSwarming(ctx)
	if swarming == nil {
		return nil
	}

	enc := base64.StdEncoding
	decBytes := make([]byte, enc.DecodedLen(len(swarming.SecretBytes)))
	_, err := enc.Decode(decBytes, swarming.SecretBytes)
	if err != nil {
		log.Fatalf("secret_bytes provided, but decode-able: %v", err)
	}
	secrets := new(testSecrets)
	if err := json.Unmarshal(decBytes, secrets); err != nil {
		log.Fatalf("secret_bytes provided, but unreadable: %v", err)
	}
	return secrets
}

// StartSecretsServer starts a server to serve test secrets at localhost:<|port|>.
func StartSecretsServer(ctx context.Context, port int) {
	secrets := getSecrets(ctx)
	if secrets == nil {
		return
	}

	log.Printf("Setting up secrets server at localhost:%d\n", port)
	s := &http.Server{
		Addr:    ":" + strconv.Itoa(port),
		Handler: http.HandlerFunc(secrets.serveSecret),
	}

	go func() {
		if err := s.ListenAndServe(); err != nil {
			log.Print(err)
		}
	}()

	go func() {
		select {
		case <-ctx.Done():
			log.Printf("Shutting down secrets server at localhost:%d\n", port)
			if err := s.Shutdown(context.Background()); err != nil {
				log.Print(err)
			}
		default:
		}
	}()
}
