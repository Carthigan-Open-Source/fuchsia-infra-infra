// Copyright 2020 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package props

import (
	"bytes"
	"fmt"

	"github.com/golang/protobuf/jsonpb"
	buildbucketpb "go.chromium.org/luci/buildbucket/proto"
	"go.chromium.org/luci/luciexe/exe"
	"google.golang.org/protobuf/runtime/protoiface"
)

// Set input property on Build.Input.Properties.
func SetInputProperty(build *buildbucketpb.Build, key string, value interface{}) error {
	return exe.WriteProperties(build.Input.Properties, map[string]interface{}{
		key: value,
	})
}

// Gets string input property from Build.Input.Properties.
// If property was not set, returns empty string and a nil error.
func GetStringInputProperty(build *buildbucketpb.Build, key string) (string, error) {
	var val string
	if err := exe.ParseProperties(build.Input.Properties, map[string]interface{}{
		key: &val,
	}); err != nil {
		return "", fmt.Errorf("failed to read %s property: %w", key, err)
	}
	return val, nil
}

// GetBoolInputProperty reads a boolean input property from
// Build.Input.Properties. If the property is not set, returns false and a nil
// error.
func GetBoolInputProperty(build *buildbucketpb.Build, key string) (bool, error) {
	var val bool
	if err := exe.ParseProperties(build.Input.Properties, map[string]interface{}{
		key: &val,
	}); err != nil {
		return false, fmt.Errorf("failed to read %s property: %w", key, err)
	}
	return val, nil
}

// GetProtoInputProperty parses an input property whose value is encoded as
// jsonpb. If the property is not set, it will return a nil error and leave the
// proto message as-is.
func GetProtoInputProperty(build *buildbucketpb.Build, key string, m protoiface.MessageV1) error {
	// We can't use `exe.ParseProperties` because it doesn't support parsing a
	// nested property into a protobuf, so we have to instead retrieve the raw
	// value ourselves and deserialize it to a proto object.
	val := build.Input.Properties.Fields[key]
	if val == nil {
		return nil
	}
	var jsonBuf bytes.Buffer
	if err := (&jsonpb.Marshaler{}).Marshal(&jsonBuf, val); err != nil {
		return err
	}
	if err := jsonpb.Unmarshal(&jsonBuf, m); err != nil {
		return fmt.Errorf("failed to deserialize %q property: %w", key, err)
	}
	return nil
}
