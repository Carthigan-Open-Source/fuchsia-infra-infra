// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

// Package rbetreetest provides an in-memory REAPI v2 CAS server for tests of code
// that uses the rbetree CAS client.
package rbetreetest

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	repb "github.com/bazelbuild/remote-apis/build/bazel/remote/execution/v2"
	"github.com/bazelbuild/remote-apis/build/bazel/semver"
	"github.com/klauspost/compress/zstd"
	bspb "google.golang.org/genproto/googleapis/bytestream"
	rpcstatus "google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// MaxBatchBytes is the MaxBatchTotalSizeBytes the server advertises; larger blobs go
// through ByteStream.
const MaxBatchBytes = 4 << 20

// CAS is an in-memory Capabilities, ContentAddressableStorage and ByteStream server
// (including zstd compressed-blobs resources).
type CAS struct {
	repb.UnimplementedCapabilitiesServer
	repb.UnimplementedContentAddressableStorageServer
	bspb.UnimplementedByteStreamServer

	// Addr is the server's host:port.
	Addr string

	mu    sync.Mutex
	blobs map[string][]byte // "<hash>/<size>" -> contents

	batchUpdateZstd bool

	BatchUpdates     atomic.Int32 // BatchUpdateBlobs calls
	BatchUpdatesZstd atomic.Int32 // zstd requests inside BatchUpdateBlobs
	BatchReads       atomic.Int32 // BatchReadBlobs calls
	StreamReads      atomic.Int32 // ByteStream.Read calls
	StreamWritesZstd atomic.Int32 // ByteStream.Write calls to compressed-blobs/zstd
}

// NewCAS starts a server on a loopback port for the duration of the test. If
// batchUpdateZstd is set, it advertises zstd for BatchUpdateBlobs (RBE does not).
func NewCAS(t testing.TB, batchUpdateZstd bool) *CAS {
	t.Helper()
	return startCAS(t, batchUpdateZstd)
}

// NewTLSCAS starts a TLS-enabled server on 127.0.0.1 requiring "Bearer "+wantToken
// in incoming RPC metadata, returning the server and its PEM root certificate path.
func NewTLSCAS(t testing.TB, wantToken string) (*CAS, string) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal(err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	tlsCert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	caPath := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(caPath, certPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	checkAuth := func(ctx context.Context) error {
		md, ok := metadata.FromIncomingContext(ctx)
		if !ok {
			return status.Error(codes.Unauthenticated, "missing metadata")
		}
		// Never echo the received header: on a builder it can be a real token.
		if got := md.Get("authorization"); len(got) != 1 || got[0] != "Bearer "+wantToken {
			return status.Errorf(codes.Unauthenticated, "authorization header (%d values) is not the expected test bearer token", len(got))
		}
		return nil
	}
	s := startCAS(t, false,
		grpc.Creds(credentials.NewServerTLSFromCert(&tlsCert)),
		grpc.UnaryInterceptor(func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
			if err := checkAuth(ctx); err != nil {
				return nil, err
			}
			return handler(ctx, req)
		}),
		grpc.StreamInterceptor(func(srv any, ss grpc.ServerStream, _ *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
			if err := checkAuth(ss.Context()); err != nil {
				return err
			}
			return handler(srv, ss)
		}),
	)
	return s, caPath
}

func startCAS(t testing.TB, batchUpdateZstd bool, extraOpts ...grpc.ServerOption) *CAS {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &CAS{Addr: lis.Addr().String(), blobs: map[string][]byte{}, batchUpdateZstd: batchUpdateZstd}
	opts := append([]grpc.ServerOption{grpc.MaxRecvMsgSize(16 << 20), grpc.MaxSendMsgSize(16 << 20)}, extraOpts...)
	gs := grpc.NewServer(opts...)
	repb.RegisterCapabilitiesServer(gs, s)
	repb.RegisterContentAddressableStorageServer(gs, s)
	bspb.RegisterByteStreamServer(gs, s)
	go func() { _ = gs.Serve(lis) }()
	t.Cleanup(gs.Stop)
	return s
}

func key(hash string, size int64) string { return hash + "/" + strconv.FormatInt(size, 10) }

// Put stores data and returns its "<hash>/<size>" digest.
func (s *CAS) Put(data []byte) string {
	sum := sha256.Sum256(data)
	k := key(hex.EncodeToString(sum[:]), int64(len(data)))
	s.mu.Lock()
	defer s.mu.Unlock()
	s.blobs[k] = append([]byte(nil), data...)
	return k
}

// Has reports whether the blob with digest "<hash>/<size>" is stored.
func (s *CAS) Has(digest string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.blobs[digest]
	return ok
}

func (s *CAS) store(hash string, size int64, data []byte) error {
	sum := sha256.Sum256(data)
	if got := key(hex.EncodeToString(sum[:]), int64(len(data))); got != key(hash, size) {
		return status.Errorf(codes.InvalidArgument, "digest mismatch: want %s got %s", key(hash, size), got)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.blobs[key(hash, size)] = data
	return nil
}

func (s *CAS) load(hash string, size int64) ([]byte, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.blobs[key(hash, size)]
	return b, ok || size == 0
}

var encoder, _ = zstd.NewWriter(nil)

func unzstd(data []byte) ([]byte, error) {
	dec, err := zstd.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	defer dec.Close()
	return io.ReadAll(dec)
}

func (s *CAS) GetCapabilities(context.Context, *repb.GetCapabilitiesRequest) (*repb.ServerCapabilities, error) {
	var batchComps []repb.Compressor_Value
	if s.batchUpdateZstd {
		batchComps = []repb.Compressor_Value{repb.Compressor_ZSTD}
	}
	return &repb.ServerCapabilities{
		CacheCapabilities: &repb.CacheCapabilities{
			DigestFunctions:                 []repb.DigestFunction_Value{repb.DigestFunction_SHA256},
			MaxBatchTotalSizeBytes:          MaxBatchBytes,
			SupportedCompressors:            []repb.Compressor_Value{repb.Compressor_IDENTITY, repb.Compressor_ZSTD},
			SupportedBatchUpdateCompressors: batchComps,
		},
		LowApiVersion:  &semver.SemVer{Major: 2},
		HighApiVersion: &semver.SemVer{Major: 2, Minor: 3},
	}, nil
}

func (s *CAS) FindMissingBlobs(_ context.Context, req *repb.FindMissingBlobsRequest) (*repb.FindMissingBlobsResponse, error) {
	resp := &repb.FindMissingBlobsResponse{}
	for _, d := range req.GetBlobDigests() {
		if _, ok := s.load(d.GetHash(), d.GetSizeBytes()); !ok {
			resp.MissingBlobDigests = append(resp.MissingBlobDigests, d)
		}
	}
	return resp, nil
}

func (s *CAS) BatchUpdateBlobs(_ context.Context, req *repb.BatchUpdateBlobsRequest) (*repb.BatchUpdateBlobsResponse, error) {
	s.BatchUpdates.Add(1)
	resp := &repb.BatchUpdateBlobsResponse{}
	for _, r := range req.GetRequests() {
		data := r.GetData()
		switch r.GetCompressor() {
		case repb.Compressor_IDENTITY:
		case repb.Compressor_ZSTD:
			if !s.batchUpdateZstd {
				return nil, status.Error(codes.InvalidArgument, "compression is not supported in BatchUpdateBlobs")
			}
			s.BatchUpdatesZstd.Add(1)
			var err error
			if data, err = unzstd(data); err != nil {
				return nil, err
			}
		default:
			return nil, status.Errorf(codes.InvalidArgument, "unsupported compressor %v", r.GetCompressor())
		}
		if err := s.store(r.GetDigest().GetHash(), r.GetDigest().GetSizeBytes(), data); err != nil {
			return nil, err
		}
		resp.Responses = append(resp.Responses, &repb.BatchUpdateBlobsResponse_Response{Digest: r.GetDigest(), Status: &rpcstatus.Status{}})
	}
	return resp, nil
}

func (s *CAS) BatchReadBlobs(_ context.Context, req *repb.BatchReadBlobsRequest) (*repb.BatchReadBlobsResponse, error) {
	s.BatchReads.Add(1)
	resp := &repb.BatchReadBlobsResponse{}
	for _, d := range req.GetDigests() {
		b, ok := s.load(d.GetHash(), d.GetSizeBytes())
		r := &repb.BatchReadBlobsResponse_Response{Digest: d, Data: b, Status: &rpcstatus.Status{}}
		if !ok {
			r.Status.Code = int32(codes.NotFound)
		}
		resp.Responses = append(resp.Responses, r)
	}
	return resp, nil
}

// parseResource parses ".../blobs/<hash>/<size>" or ".../compressed-blobs/zstd/<hash>/<size>".
func parseResource(name string) (hash string, size int64, compressed bool, err error) {
	parts := strings.Split(name, "/")
	for i := range parts {
		if parts[i] == "compressed-blobs" && i+1 < len(parts) && parts[i+1] == "zstd" {
			compressed = true
			parts[i+1] = "blobs"
			continue
		}
		if parts[i] == "blobs" && i+2 < len(parts) {
			size, err = strconv.ParseInt(parts[i+2], 10, 64)
			return parts[i+1], size, compressed, err
		}
	}
	return "", 0, false, fmt.Errorf("unrecognized resource name %q", name)
}

func (s *CAS) Write(stream bspb.ByteStream_WriteServer) error {
	var name string
	var buf bytes.Buffer
	for {
		req, err := stream.Recv()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if req.GetResourceName() != "" {
			name = req.GetResourceName()
		}
		buf.Write(req.GetData())
		if req.GetFinishWrite() {
			break
		}
	}
	hash, size, compressed, err := parseResource(name)
	if err != nil {
		return status.Error(codes.InvalidArgument, err.Error())
	}
	data := buf.Bytes()
	if compressed {
		s.StreamWritesZstd.Add(1)
		if data, err = unzstd(data); err != nil {
			return status.Error(codes.InvalidArgument, err.Error())
		}
	}
	if err := s.store(hash, size, data); err != nil {
		return err
	}
	return stream.SendAndClose(&bspb.WriteResponse{CommittedSize: int64(buf.Len())})
}

func (s *CAS) Read(req *bspb.ReadRequest, stream bspb.ByteStream_ReadServer) error {
	s.StreamReads.Add(1)
	hash, size, compressed, err := parseResource(req.GetResourceName())
	if err != nil {
		return status.Error(codes.InvalidArgument, err.Error())
	}
	data, ok := s.load(hash, size)
	if !ok {
		return status.Errorf(codes.NotFound, "blob %s not found", key(hash, size))
	}
	if compressed {
		data = encoder.EncodeAll(data, nil)
	}
	const chunk = 512 << 10
	for off := 0; off < len(data); off += chunk {
		if err := stream.Send(&bspb.ReadResponse{Data: data[off:min(off+chunk, len(data))]}); err != nil {
			return err
		}
	}
	return nil
}
