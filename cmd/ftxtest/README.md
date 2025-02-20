# ftx-test

This is a go/luciexe binary for go/ftx.
Run `sudo apt install protoc-gen-go` to be able to run ./gen.sh

To test, you can run ./run.sh, which will run run a local build, trigger a task
in swarming, and wait for the results.

If it has been a while since ./run.sh was executed, the CAS contents may have
expired and will need to be re-uploaded. To do this, run the following command
from a google3 workspace:

```
guitar run -w //turquoise/infra/foundation/workflows:hello_swarming_workflow \
   -v citc:LOCAL --cluster=turquoise-infra-foundation
```

Once it completes, copy CAS input hash from the guitar Sponge link, and replace
`input_artifacts_digest` field inside of test/build.json. You can also
optionally update the `GUITAR_SPONGE_ID` field too.


## Authentication

- Use the `luci-auth`
executable from `tools/luci-auth` of the [prebuilt infra repository](https://fuchsia.googlesource.com/infra/prebuilt), since
some older versions of `luci-auth` use a different application id.

- Run BOTH commands:

```
$ ./prebuilt/tools/luci-auth login -scopes "https://www.googleapis.com/auth/userinfo.email"

$ ./prebuilt/tools/luci-auth login -scopes "https://www.googleapis.com/auth/cloud-platform https://www.googleapis.com/auth/userinfo.email"
```
