#!/bin/bash

# module=PREFIX is needed to strip PREFIX off of go_package specified in .proto file
protoc --go_out=. --go_opt=module=go.fuchsia.dev/infra/cmd/fxitest proto/input.proto
# Write a binary protobuf message for tests
protoc --encode=InputProperties proto/input.proto <test/input.textproto >test/input.pb
