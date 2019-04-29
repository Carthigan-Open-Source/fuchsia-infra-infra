// Copyright 2019 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package builtins

import (
	"fmt"

	"fuchsia.googlesource.com/infra/infra/fxicfg/state"
	"go.starlark.net/starlark"
)

// setOutputDir sets the directory where output files are generated. This must be given
// relative to the main starlark entrypoint file. It is an error to call this more than
// once, even if the directory is the same each time.
func setOutputDir(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var dir string
	if err := starlark.UnpackPositionalArgs("set_output_dir", args, kwargs, 0, &dir); err != nil {
		return starlark.None, err
	}
	return starlark.None, state.UpdateThreadState(thread, func(s *state.State) error {
		if s.OutputDir != "" {
			return fmt.Errorf("output dir already set: %q", s.OutputDir)
		}
		s.OutputDir = dir
		return nil
	})
}
