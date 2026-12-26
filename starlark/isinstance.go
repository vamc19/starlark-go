// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package starlark

import (
	"fmt"

	"go.starlark.net/internal/compile"
	"go.starlark.net/resolve"
)

// A TypeValue is a Starlark value that represents an application-defined
// reified type, suitable for use with isinstance.
//
// Implementations should be immutable and safe for concurrent use.
type TypeValue interface {
	Value

	// IsInstance reports whether v is an instance of this type.
	IsInstance(v Value) (bool, error)
}

// typeEnv supplies the runtime bindings needed to resolve references in a
// compiled type descriptor.
type typeEnv struct {
	module   *Module
	locals   []Value
	freevars Tuple
}

// builtinTypeTag reports the runtime type tag denoted by a built-in type value
// or by the None singleton.
func builtinTypeTag(v Value) (string, bool) {
	if _, ok := v.(NoneType); ok {
		return "NoneType", true
	}
	b, ok := v.(*Builtin)
	if !ok {
		return "", false
	}
	for _, entry := range builtinTypeNames {
		if u, ok := Universe[entry.name].(*Builtin); ok && u == b {
			return entry.tag, true
		}
	}
	return "", false
}

var builtinTypeNames = [...]struct{ name, tag string }{
	{"bool", "bool"},
	{"bytes", "bytes"},
	{"dict", "dict"},
	{"float", "float"},
	{"int", "int"},
	{"list", "list"},
	{"set", "set"},
	{"str", "string"},
	{"tuple", "tuple"},
}

const (
	aliasVisiting uint8 = iota + 1
	aliasDone
)

// isInstanceValue reports whether x matches the compiled type descriptor desc.
func isInstanceValue(x Value, desc *compile.TypeDesc, env typeEnv) (bool, error) {
	tags := make(map[string]bool)
	var preds []TypeValue
	// Memoize alias expansion only within this call: a forward-referenced
	// global may be uninitialized now but valid on a later call.
	state := make(map[*TypeAlias]uint8)

	var addDesc func(*compile.TypeDesc, typeEnv) error
	var addValue func(Value, typeEnv) error

	addDesc = func(d *compile.TypeDesc, env typeEnv) error {
		if d == nil {
			return fmt.Errorf("isinstance: invalid type")
		}
		for _, leaf := range d.Leaves {
			switch leaf.Kind {
			case compile.TypeUnsupported:
				msg := leaf.Msg
				if msg == "" {
					msg = "isinstance: invalid type"
				}
				return fmt.Errorf("%s", msg)
			case compile.TypeRef:
				v, err := env.loadTypeRef(leaf)
				if err != nil {
					return err
				}
				if err := addValue(v, env); err != nil {
					return err
				}
			default:
				return fmt.Errorf("isinstance: invalid type descriptor")
			}
		}
		return nil
	}

	addValue = func(v Value, env typeEnv) error {
		if v == nil {
			return fmt.Errorf("isinstance: invalid type")
		}
		if alias, ok := v.(*TypeAlias); ok {
			switch state[alias] {
			case aliasVisiting:
				return fmt.Errorf("type alias cycle involving %s", alias.Name)
			case aliasDone:
				return nil
			}
			state[alias] = aliasVisiting
			if alias.desc == nil {
				return fmt.Errorf("isinstance: invalid type alias %s", alias.Name)
			}
			if err := addDesc(alias.desc, typeEnv{module: alias.module, locals: alias.locals}); err != nil {
				return err
			}
			state[alias] = aliasDone
			return nil
		}
		if tag, ok := builtinTypeTag(v); ok {
			tags[tag] = true
			return nil
		}
		if tv, ok := v.(TypeValue); ok {
			preds = append(preds, tv)
			return nil
		}
		return fmt.Errorf("isinstance: second argument must be a type, got %s", v.Type())
	}

	if err := addDesc(desc, env); err != nil {
		return false, err
	}
	if tags[x.Type()] {
		return true, nil
	}
	for _, pred := range preds {
		ok, err := pred.IsInstance(x)
		if err != nil {
			return false, err
		}
		if ok {
			return true, nil
		}
	}
	return false, nil
}

// loadTypeRef loads the runtime value named by a type descriptor leaf,
// applying any attribute path.
func (env typeEnv) loadTypeRef(leaf compile.TypeLeaf) (Value, error) {
	var v Value
	switch leaf.Scope {
	case resolve.Local:
		if int(leaf.Index) >= len(env.locals) {
			return nil, fmt.Errorf("local variable %s referenced before assignment", leaf.Name)
		}
		v = env.locals[leaf.Index]
		if c, ok := v.(*cell); ok {
			v = c.v
		}
		if v == nil {
			return nil, fmt.Errorf("local variable %s referenced before assignment", leaf.Name)
		}

	case resolve.Cell:
		if int(leaf.Index) >= len(env.locals) {
			return nil, fmt.Errorf("local variable %s referenced before assignment", leaf.Name)
		}
		v = env.locals[leaf.Index]
		if c, ok := v.(*cell); ok {
			if c == nil {
				return nil, fmt.Errorf("local variable %s referenced before assignment", leaf.Name)
			}
			v = c.v
		}
		if v == nil {
			return nil, fmt.Errorf("local variable %s referenced before assignment", leaf.Name)
		}

	case resolve.Free:
		if int(leaf.Index) >= len(env.freevars) {
			return nil, fmt.Errorf("local variable %s referenced before assignment", leaf.Name)
		}
		c, ok := env.freevars[leaf.Index].(*cell)
		if !ok || c == nil || c.v == nil {
			return nil, fmt.Errorf("local variable %s referenced before assignment", leaf.Name)
		}
		v = c.v

	case resolve.Global:
		if env.module == nil || int(leaf.Index) >= len(env.module.globals) {
			return nil, fmt.Errorf("global variable %s referenced before assignment", leaf.Name)
		}
		v = env.module.globals[leaf.Index]
		if v == nil {
			return nil, fmt.Errorf("global variable %s referenced before assignment", leaf.Name)
		}

	case resolve.Predeclared:
		if env.module == nil {
			return nil, fmt.Errorf("predeclared variable %s is uninitialized", leaf.Name)
		}
		v = env.module.predeclared[leaf.Name]
		if v == nil {
			return nil, fmt.Errorf("predeclared variable %s is uninitialized", leaf.Name)
		}

	case resolve.Universal:
		var ok bool
		v, ok = Universe[leaf.Name]
		if !ok || v == nil {
			return nil, fmt.Errorf("undefined: %s", leaf.Name)
		}

	default:
		return nil, fmt.Errorf("invalid type reference %s", leaf.Name)
	}

	for _, attr := range leaf.Path {
		var err error
		v, err = getAttr(v, attr)
		if err != nil {
			return nil, err
		}
	}
	return v, nil
}
