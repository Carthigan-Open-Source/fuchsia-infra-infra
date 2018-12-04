// Copyright 2018 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

// Package service defines the "service layer".  It abstracts all protobuf and gRPC code
// from higher-layers.
//
// Occasionally, MockService must be regenerated when the Service interface changes.  To
// do this, run the following command:
//
//    mockgen -destination=mock_service.go -source=service.go -package=service Service
//
// Do not forget to add the Fuchsia copyright header at the top of the generated file.
package service
