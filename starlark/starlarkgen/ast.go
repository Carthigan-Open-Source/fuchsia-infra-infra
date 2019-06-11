// Copyright 2019 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package starlarkgen

import (
	"bytes"
	"fmt"
	"reflect"

	"fuchsia.googlesource.com/infra/infra/starlark/starlarkfmt"
)

type Node interface {
	String() string
}

type ConstructorCall struct {
	Package  string
	Typename string
	Kwargs   []Node
}

func (c ConstructorCall) String() string {
	args := new(bytes.Buffer)
	for _, arg := range c.Kwargs {
		args.WriteString(arg.String() + ",")
	}
	return fmt.Sprintf("%s.%s(%s)", c.Package, c.Typename, args)
}

type Kwarg struct {
	Keyword string
	Value   Node
}

func (kwarg Kwarg) String() string {
	return fmt.Sprintf("%s=%s", kwarg.Keyword, kwarg.Value)
}

type Primitive struct {
	Value reflect.Value
}

func (a Primitive) String() string {
	return starlarkfmt.Format(a.Value)
}
