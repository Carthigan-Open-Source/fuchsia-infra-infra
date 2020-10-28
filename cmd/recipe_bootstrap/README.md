# Recipe Bootstrapping

The recipe bootstrapping tool reads a build.proto from stdin, resolves the
appropriate recipe version to use, and executes the build.

The tool implements the
[luciexe protocol](https://pkg.go.dev/go.chromium.org/luci/luciexe). Fuchsia
Buildbucket builders which require recipe versioning should configure the tool
as their executable. See the
[lucicfg documentation](https://chromium.googlesource.com/infra/luci/luci-go/+/master/lucicfg/doc/#luci.executable)
for more information.

## Recipe version resolution

The "recipe version" is a recipes.git revision, which is resolved through a
decision tree on build.proto. See [main file](main.go).

## Recipe checkout & execution

Once the recipe version is resolved, a checkout of recipes.git is performed.
Within the checkout, `recipes.py luciexe` is exec'd to advance into build
execution.
