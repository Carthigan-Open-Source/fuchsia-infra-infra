# Tilo

Tilo is short for "Test Invocation LOgger".  It is a library for publishing build and test
results to the [Cloud Source] build and test results UI. ([example][UI example])

# Testing

## Generate gRPC mocks

Tilo gRPC code is tested using mocks generated from Google APIs.  If those APIs change,
the mocks need to be regenerated. To do this:

First, install [gomock]:

```sh
go get github.com/golang/mock/gomock
go install github.com/golang/mock/mockgen
```

Run gomock to generate gRPC mocks of the ResultStore API's `ResultStoreUploadClient`
interface:

```sh
PKG=google.golang.org/genproto/googleapis/devtools/resultstore/v2
OUT=tilo/resultstore/mocks/mocks.go
mockgen $PKG ResultStoreUploadClient > $OUT
```

### Docs:

* mockgen: https://github.com/golang/mock#running-mockgen
* gomock example: https://github.com/grpc/grpc-go/blob/master/Documentation/gomock-example.md


[gomock]: https://github.com/golang/mock
[Cloud Source]: https://cloud.google.com/source-repositories
[UI example]: https://source.cloud.google.com/results/invocations/2313fcd9-f070-479d-9d32-040f51825208/targets