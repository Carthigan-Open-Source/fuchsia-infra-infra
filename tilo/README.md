# Tilo

Tilo is short for "Test Invocation LOgger".  It is a library for publishing build and test
results to the [Cloud Source] build and test results UI. ([example][UI example])

## Code Generation

Tilo is tested using generated mocks of gRPC APIs and various interfaces.  When these APIs
change, mocks must be regenerated with `go generate ./...`  The developer must have
[gomock] installed.

[gomock]: https://github.com/golang/mock
[Cloud Source]: https://cloud.google.com/source-repositories
[UI example]: https://source.cloud.google.com/results/invocations/2313fcd9-f070-479d-9d32-040f51825208/targets