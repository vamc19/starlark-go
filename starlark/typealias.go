// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package starlark

import (
	"fmt"

	"go.starlark.net/internal/compile"
	"go.starlark.net/syntax"
)

// A TypeAlias is the marker value bound by a type alias statement
// ex: "type Numeric = int | float".
type TypeAlias struct {
	Name string

	// desc and environment used to resolve the aliased type expression.
	desc   *compile.TypeDesc
	module *Module
	locals []Value
}

func (a *TypeAlias) String() string { return "<typealias " + a.Name + ">" }
func (a *TypeAlias) Type() string   { return "typealias" }
func (a *TypeAlias) Freeze()        {}
func (a *TypeAlias) Truth() Bool    { return True }

func (a *TypeAlias) Hash() (uint32, error) { return hashString(a.Name), nil }

func (a *TypeAlias) CompareSameType(op syntax.Token, y Value, depth int) (bool, error) {
	switch op {
	case syntax.EQL:
		return a.Name == y.(*TypeAlias).Name, nil
	case syntax.NEQ:
		return a.Name != y.(*TypeAlias).Name, nil
	}
	return false, fmt.Errorf("%s %s %s not implemented", a.Type(), op, y.Type())
}

// IsInstance reports whether v is an instance of the aliased type.
func (a *TypeAlias) IsInstance(v Value) (bool, error) {
	if a.desc == nil {
		return false, fmt.Errorf("isinstance: invalid type alias %s", a.Name)
	}
	return isInstanceValue(v, a.desc, typeEnv{module: a.module, locals: a.locals})
}
