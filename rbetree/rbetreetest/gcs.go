// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package rbetreetest

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"hash/crc32"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
)

// GCS is an in-memory fake of the GCS JSON API calls that rbetree's tree index makes:
// single-request (multipart) uploads, optionally with ifGenerationMatch=0, media
// downloads, and single-page listings.
type GCS struct {
	// Endpoint is the JSON API endpoint to pass to the storage client.
	Endpoint string

	mu      sync.Mutex
	objects map[string][]byte // "<bucket>/<object>" -> contents
}

// NewGCS starts a fake GCS server that is shut down when t finishes.
func NewGCS(t testing.TB) *GCS {
	g := &GCS{objects: map[string][]byte{}}
	srv := httptest.NewServer(http.HandlerFunc(g.serve))
	t.Cleanup(srv.Close)
	g.Endpoint = srv.URL + "/storage/v1/"
	return g
}

// Object returns the contents of an object, and whether it exists.
func (g *GCS) Object(bucket, name string) ([]byte, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	data, ok := g.objects[bucket+"/"+name]
	return data, ok
}

func (g *GCS) serve(w http.ResponseWriter, r *http.Request) {
	// Uploads:   POST /upload/storage/v1/b/<bucket>/o?uploadType=multipart
	// Downloads: GET  /storage/v1/b/<bucket>/o/<object>?alt=media
	// Listings:  GET  /storage/v1/b/<bucket>/o?prefix=<prefix>
	if rest, ok := strings.CutPrefix(r.URL.Path, "/upload/storage/v1/b/"); ok && r.Method == http.MethodPost {
		bucket, _, _ := strings.Cut(rest, "/")
		g.upload(w, r, bucket)
		return
	}
	if rest, ok := strings.CutPrefix(r.URL.Path, "/storage/v1/b/"); ok && r.Method == http.MethodGet && r.URL.Query().Get("alt") == "media" {
		bucket, name, _ := strings.Cut(rest, "/o/")
		data, ok := g.Object(bucket, name)
		if !ok {
			writeError(w, http.StatusNotFound, "No such object: "+bucket+"/"+name)
			return
		}
		_, _ = w.Write(data)
		return
	}
	if rest, ok := strings.CutPrefix(r.URL.Path, "/storage/v1/b/"); ok && r.Method == http.MethodGet && strings.HasSuffix(rest, "/o") {
		g.list(w, strings.TrimSuffix(rest, "/o"), r.URL.Query().Get("prefix"))
		return
	}
	writeError(w, http.StatusNotImplemented, r.Method+" "+r.URL.String())
}

func (g *GCS) upload(w http.ResponseWriter, r *http.Request, bucket string) {
	_, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || r.URL.Query().Get("uploadType") != "multipart" {
		writeError(w, http.StatusBadRequest, "want a multipart upload")
		return
	}
	mr := multipart.NewReader(r.Body, params["boundary"])
	var meta struct {
		Name string `json:"name"`
	}
	part, err := mr.NextPart()
	if err == nil {
		err = json.NewDecoder(part).Decode(&meta)
	}
	var data []byte
	if err == nil {
		if part, err = mr.NextPart(); err == nil {
			data, err = io.ReadAll(part)
		}
	}
	if err != nil || meta.Name == "" {
		writeError(w, http.StatusBadRequest, "bad multipart upload")
		return
	}
	g.mu.Lock()
	if _, exists := g.objects[bucket+"/"+meta.Name]; exists && r.URL.Query().Get("ifGenerationMatch") == "0" {
		g.mu.Unlock()
		writeError(w, http.StatusPreconditionFailed, "At least one of the pre-conditions you specified did not hold.")
		return
	}
	g.objects[bucket+"/"+meta.Name] = data
	g.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	// The client checks the CRC32C of what it uploaded against the server's.
	crc := binary.BigEndian.AppendUint32(nil, crc32.Checksum(data, crc32.MakeTable(crc32.Castagnoli)))
	_ = json.NewEncoder(w).Encode(map[string]string{
		"bucket": bucket, "name": meta.Name, "generation": "1", "crc32c": base64.StdEncoding.EncodeToString(crc),
	})
}

func (g *GCS) list(w http.ResponseWriter, bucket, prefix string) {
	g.mu.Lock()
	var items []map[string]string
	for k := range g.objects {
		if name, ok := strings.CutPrefix(k, bucket+"/"); ok && strings.HasPrefix(name, prefix) {
			items = append(items, map[string]string{"bucket": bucket, "name": name})
		}
	}
	g.mu.Unlock()
	slices.SortFunc(items, func(a, b map[string]string) int { return strings.Compare(a["name"], b["name"]) })
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"kind": "storage#objects", "items": items})
}

func writeError(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": code, "message": msg}})
}
