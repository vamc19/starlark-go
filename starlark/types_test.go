// Copyright 2026 The Bazel Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package starlark_test

import (
	"bytes"
	"fmt"
	"sort"
	"strings"
	"testing"

	"go.starlark.net/starlark"
	"go.starlark.net/syntax"
)

func TestTypeAnnotationsExec(t *testing.T) {
	opts := &syntax.FileOptions{TypeAnnotations: true}
	thread := &starlark.Thread{Name: "types"}
	const src = `
type Numeric = int | float
type Pair[K, V] = dict[K, V]
x: Numeric = 1
y: Numeric
y = 2
z: int = "not an int"
def f(v: int) -> int:
    return cast(int, v)
def g[T](v: T) -> T:
    return v
result = [x, y, z, f(3), g(7), type(Numeric), type(Pair)]
`
	globals, err := starlark.ExecFileOptions(opts, thread, "types.star", src, nil)
	if err != nil {
		t.Fatal(err)
	}
	const want = `[1, 2, "not an int", 3, 7, "typealias", "typealias"]`
	if got := globals["result"].String(); got != want {
		t.Errorf("result = %s, want %s", got, want)
	}
	for _, name := range []string{"Numeric", "Pair"} {
		alias, ok := globals[name].(*starlark.TypeAlias)
		if !ok {
			t.Errorf("%s = %T, want *starlark.TypeAlias", name, globals[name])
			continue
		}
		if alias.Name != name {
			t.Errorf("%s.Name = %q, want %q", name, alias.Name, name)
		}
	}
}

func TestTypeAnnotationsUnassigned(t *testing.T) {
	opts := &syntax.FileOptions{TypeAnnotations: true}
	for _, test := range []struct {
		name, src, want string
	}{
		{
			"local",
			"def f():\n    x: int\n    return x\nf()\n",
			"local variable x referenced before assignment",
		},
		{
			"global",
			"x: int\n_ = x\n",
			"global variable x referenced before assignment",
		},
		{
			"cell",
			"def f():\n    x: int\n    def g():\n        return x\n    return g()\nf()\n",
			"local variable x referenced before assignment",
		},
	} {
		thread := &starlark.Thread{Name: test.name}
		_, err := starlark.ExecFileOptions(opts, thread, test.name+".star", test.src, nil)
		if err == nil {
			t.Errorf("%s: exec succeeded, want error %q", test.name, test.want)
			continue
		}
		if got := err.Error(); !strings.Contains(got, test.want) {
			t.Errorf("%s: error = %q, want substring %q", test.name, got, test.want)
		}
	}
}

func TestIsInstanceBasic(t *testing.T) {
	opts := &syntax.FileOptions{TypeAnnotations: true, Set: true}
	const src = `
type Numeric = int | float
type IntAlias = int
def check(T, x):
    return isinstance(x, T)
def make_checker(T):
    return lambda x: isinstance(x, T)
def local_alias(x):
    T = str
    return isinstance(x, T)

results = [
    isinstance(1, int),
    isinstance(1, float),
    isinstance(1, bool),
    isinstance(True, int),
    isinstance("x", str),
    isinstance("x", int),
    isinstance(b"x", bytes),
    isinstance(1.0, float),
    isinstance(None, None),
    isinstance(None, int),
    isinstance(1, None),
    isinstance(1, Numeric),
    isinstance(1.5, Numeric),
    isinstance("x", Numeric),
    isinstance(1, IntAlias),
    isinstance([1], list),
    isinstance([1], list | dict),
    isinstance({}, list | dict),
    isinstance((1,), tuple),
    isinstance({}, dict),
    isinstance(set(), set),
    isinstance(1, (int)),
    isinstance(1, int | None),
    check(int, 2),
    check(int, "x"),
    make_checker(int)(3),
    local_alias("a"),
    local_alias(1),
]
`
	globals, err := starlark.ExecFileOptions(opts, &starlark.Thread{Name: "isinstance"}, "isinstance.star", src, nil)
	if err != nil {
		t.Fatal(err)
	}
	const want = `[True, False, False, False, True, False, True, True, True, False, False, True, True, False, True, True, True, True, True, True, True, True, True, True, False, True, True, False]`
	if got := globals["results"].String(); got != want {
		t.Errorf("results = %s, want %s", got, want)
	}
}

func TestIsInstanceAliasForwardAndCycle(t *testing.T) {
	opts := &syntax.FileOptions{TypeAnnotations: true}
	const src = `
type A = B
type B = int | None
results = [
    isinstance(1, A),
    isinstance(None, A),
    isinstance("x", A),
]
`
	globals, err := starlark.ExecFileOptions(opts, &starlark.Thread{Name: "aliases"}, "aliases.star", src, nil)
	if err != nil {
		t.Fatal(err)
	}
	const want = `[True, True, False]`
	if got := globals["results"].String(); got != want {
		t.Errorf("results = %s, want %s", got, want)
	}
}

func TestIsInstanceAliasDAG(t *testing.T) {
	const depth = 22
	probe := &countingType{}
	var src strings.Builder
	src.WriteString("type A0 = Probe\n")
	for i := 1; i <= depth; i++ {
		fmt.Fprintf(&src, "type A%d = A%d | A%d\n", i, i-1, i-1)
	}
	fmt.Fprintf(&src, "r = isinstance(1, A%d)\n", depth)

	opts := &syntax.FileOptions{TypeAnnotations: true}
	globals, err := starlark.ExecFileOptions(opts, &starlark.Thread{Name: "alias-dag"}, "alias_dag.star", src.String(), starlark.StringDict{"Probe": probe})
	if err != nil {
		t.Fatal(err)
	}
	if got := globals["r"]; got != starlark.False {
		t.Errorf("r = %v, want False", got)
	}
	if probe.calls != 1 {
		t.Errorf("Probe.IsInstance called %d times, want 1", probe.calls)
	}
}

func TestIsInstanceErrors(t *testing.T) {
	opts := &syntax.FileOptions{TypeAnnotations: true}
	for _, test := range []struct {
		name, src, want string
	}{
		{
			"not a type",
			"T = 1\nisinstance(1, T)\n",
			"second argument must be a type",
		},
		{
			"parameterized collection alias",
			"type L = list[int]\nisinstance([], L)\n",
			"isinstance cannot be used with parameterized collection types",
		},
		{
			"tuple alias",
			"type Tup = (int, str)\nisinstance((1, \"x\"), Tup)\n",
			"isinstance cannot be used with parameterized collection types",
		},
		{
			"self cycle",
			"type A = A\nisinstance(1, A)\n",
			"type alias cycle",
		},
		{
			"mutual cycle",
			"type A = B\ntype B = A\nisinstance(1, A)\n",
			"type alias cycle",
		},
		{
			"forward uninitialized",
			"type A = B\nisinstance(1, A)\ntype B = int\n",
			"global variable B referenced before assignment",
		},
	} {
		_, err := starlark.ExecFileOptions(opts, &starlark.Thread{Name: test.name}, test.name+".star", test.src, nil)
		if err == nil {
			t.Errorf("%s: exec succeeded, want error containing %q", test.name, test.want)
			continue
		}
		if got := err.Error(); !strings.Contains(got, test.want) {
			t.Errorf("%s: error = %q, want substring %q", test.name, got, test.want)
		}
	}
}

func TestIsInstanceStaticRestrictions(t *testing.T) {
	opts := &syntax.FileOptions{TypeAnnotations: true}
	for _, test := range []struct {
		name, src, want string
	}{
		{
			"parameterized list",
			"_ = isinstance([], list[int])\n",
			"isinstance cannot be used with parameterized collection types",
		},
		{
			"parameterized union",
			"_ = isinstance(None, float | list[int])\n",
			"isinstance cannot be used with parameterized collection types",
		},
		{
			"tuple type",
			"_ = isinstance((1, \"x\"), (int, str))\n",
			"isinstance cannot be used with parameterized collection types",
		},
		{
			"empty tuple type",
			"_ = isinstance((), ())\n",
			"isinstance cannot be used with parameterized collection types",
		},
		{
			"type parameter",
			"def f[T](x):\n    return isinstance(x, T)\n",
			"type parameter T cannot be used in isinstance",
		},
	} {
		_, err := starlark.ExecFileOptions(opts, &starlark.Thread{Name: test.name}, test.name+".star", test.src, nil)
		if err == nil {
			t.Errorf("%s: exec succeeded, want error containing %q", test.name, test.want)
			continue
		}
		if got := err.Error(); !strings.Contains(got, test.want) {
			t.Errorf("%s: error = %q, want substring %q", test.name, got, test.want)
		}
	}
}

func TestIsInstanceCrossModule(t *testing.T) {
	opts := &syntax.FileOptions{TypeAnnotations: true}
	const modSrc = `
type MyInt = int | None
type Bad = list[int]
`
	mod, err := starlark.ExecFileOptions(opts, &starlark.Thread{Name: "mod"}, "mod.star", modSrc, nil)
	if err != nil {
		t.Fatal(err)
	}
	thread := &starlark.Thread{
		Name: "load",
		Load: func(_ *starlark.Thread, module string) (starlark.StringDict, error) {
			if module == "mod" {
				return mod, nil
			}
			return nil, fmt.Errorf("no such module: %s", module)
		},
	}
	const src = `
load("mod", "MyInt", "Bad")
results = [
    isinstance(1, MyInt),
    isinstance(None, MyInt),
    isinstance("x", MyInt),
]
`
	globals, err := starlark.ExecFileOptions(opts, thread, "use.star", src, nil)
	if err != nil {
		t.Fatal(err)
	}
	const want = `[True, True, False]`
	if got := globals["results"].String(); got != want {
		t.Errorf("results = %s, want %s", got, want)
	}

	const badSrc = `
load("mod", "Bad")
r = isinstance([], Bad)
`
	_, err = starlark.ExecFileOptions(opts, thread, "bad.star", badSrc, nil)
	if err == nil || !strings.Contains(err.Error(), "parameterized collection") {
		t.Errorf("bad alias error = %v, want parameterized collection error", err)
	}
}

// hostType is an application-defined reified type.
type hostType struct{}

func (hostType) String() string        { return "<type host>" }
func (hostType) Type() string          { return "host_type" }
func (hostType) Freeze()               {}
func (hostType) Truth() starlark.Bool  { return starlark.True }
func (hostType) Hash() (uint32, error) { return 0, nil }
func (hostType) IsInstance(v starlark.Value) (bool, error) {
	return v.Type() == "string", nil
}

// countingType is a TypeValue that counts IsInstance calls.
type countingType struct {
	calls int
}

func (*countingType) String() string        { return "<type counting>" }
func (*countingType) Type() string          { return "counting_type" }
func (*countingType) Freeze()               {}
func (*countingType) Truth() starlark.Bool  { return starlark.True }
func (*countingType) Hash() (uint32, error) { return 0, nil }
func (c *countingType) IsInstance(starlark.Value) (bool, error) {
	c.calls++
	return false, nil
}

// typeNamespace exposes types via attributes.
type typeNamespace struct {
	types map[string]starlark.Value
}

func (n *typeNamespace) String() string        { return "<namespace>" }
func (n *typeNamespace) Type() string          { return "namespace" }
func (n *typeNamespace) Freeze()               {}
func (n *typeNamespace) Truth() starlark.Bool  { return starlark.True }
func (n *typeNamespace) Hash() (uint32, error) { return 0, nil }
func (n *typeNamespace) Attr(name string) (starlark.Value, error) {
	if v, ok := n.types[name]; ok {
		return v, nil
	}
	return nil, nil
}
func (n *typeNamespace) AttrNames() []string {
	var names []string
	for name := range n.types {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func TestIsInstanceHostTypes(t *testing.T) {
	opts := &syntax.FileOptions{TypeAnnotations: true}
	predeclared := starlark.StringDict{
		"host": hostType{},
		"foo": &typeNamespace{types: map[string]starlark.Value{
			"Host": hostType{},
		}},
	}
	const src = `
type HostAlias = host
results = [
    isinstance("x", host),
    isinstance(1, host),
    isinstance("x", foo.Host),
    isinstance("x", HostAlias),
]
`
	globals, err := starlark.ExecFileOptions(opts, &starlark.Thread{Name: "host"}, "host.star", src, predeclared)
	if err != nil {
		t.Fatal(err)
	}
	const want = `[True, False, True, True]`
	if got := globals["results"].String(); got != want {
		t.Errorf("results = %s, want %s", got, want)
	}
}

func TestIsInstanceSerialized(t *testing.T) {
	opts := &syntax.FileOptions{TypeAnnotations: true}
	const src = `
type Numeric = int | float
def check(x):
    return isinstance(x, Numeric)
results = [check(1), check("x")]
`
	_, prog, err := starlark.SourceProgramOptions(opts, "serialize.star", src, func(string) bool { return false })
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := prog.Write(&buf); err != nil {
		t.Fatal(err)
	}
	loaded, err := starlark.CompiledProgram(&buf)
	if err != nil {
		t.Fatal(err)
	}
	globals, err := loaded.Init(&starlark.Thread{Name: "serialized"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	const want = `[True, False]`
	if got := globals["results"].String(); got != want {
		t.Errorf("results = %s, want %s", got, want)
	}
}
