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

If you run into authentication issues, make sure you use the `luci-auth`
executable from `<jiri_root>/infra/fuchsia/prebuilt/tools/luci-auth`, since
some older versions of `luci-auth` use a different application id.
