// Copyright 2018 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

// Package service defines the "service layer".  It abstracts all protobuf and gRPC code
// from higher-layers.
//
//
// Run 'go generate ./...' to regenerate mock sources in this package.
//
//go:generate mockgen -destination=mocks/mocks.go google.golang.org/genproto/googleapis/devtools/resultstore/v2 ResultStoreUploadClient
//go:generate mockgen -destination=mock_service.go -source=service.go -package=service Service
package service
