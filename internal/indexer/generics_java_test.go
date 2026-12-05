package indexer

import (
	"reflect"
	"testing"
)

func TestSplitGeneric(t *testing.T) {
	for _, c := range []struct {
		ref  string
		base string
		args []string
	}{
		{"@java.util.List", "@java.util.List", nil},
		{"@java.util.List<^a.B|C>", "@java.util.List", []string{"^a.B|C"}},
		{"@java.util.Map<?K,@java.util.List<?V>>", "@java.util.Map", []string{"?K", "@java.util.List<?V>"}},
		{"@java.util.Map<,?V>", "@java.util.Map", []string{"", "?V"}},
	} {
		base, args := splitGeneric(c.ref)
		if base != c.base || !reflect.DeepEqual(args, c.args) {
			t.Errorf("splitGeneric(%q) = %q, %q; want %q, %q", c.ref, base, args, c.base, c.args)
		}
	}
}

func TestSubstituteVars(t *testing.T) {
	for _, c := range []struct {
		ref  string
		args []string
		want string
	}{
		{"@java.util.List<#0=?Node>", []string{"?Article"}, "@java.util.List<?Article>"},
		{"@java.util.List<#0=?Node>", nil, "@java.util.List<?Node>"},
		{"#1=", []string{"?K", "?V"}, "?V"},
		{"@java.util.Map<#0=,#1=>", []string{"?K", ""}, "@java.util.Map<?K,>"},
	} {
		if got := substituteVars(c.ref, c.args); got != c.want {
			t.Errorf("substituteVars(%q, %q) = %q; want %q", c.ref, c.args, got, c.want)
		}
	}
}

func TestJavaContainerCall(t *testing.T) {
	for _, c := range []struct {
		q    string
		args []string
		m    string
		want string
		ok   bool
	}{
		{"java.util.Optional", []string{"?User"}, "get", "?User", true},
		{"java.util.Optional", []string{"?User"}, "map", "", false},
		{"java.util.ArrayList", []string{"?User"}, "get", "?User", true},
		{"java.util.List", []string{"?User"}, "stream", "@java.util.stream.Stream<?User>", true},
		{"java.util.stream.Stream", []string{"?User"}, "findFirst", "@java.util.Optional<?User>", true},
		{"java.util.stream.Stream", []string{"?User"}, "collect", "", false},
		{"java.util.Map", []string{"?K", "?V"}, "get", "?V", true},
		{"java.util.Map", []string{"?K", "?V"}, "entrySet", "@java.util.Set<@java.util.Map.Entry<?K,?V>>", true},
		{"java.util.Map.Entry", []string{"?K", "?V"}, "getKey", "?K", true},
		{"java.util.List", []string{""}, "get", "", false},
	} {
		got, ok := javaContainerCall(c.q, c.args, c.m)
		if got != c.want || ok != c.ok {
			t.Errorf("javaContainerCall(%q, %q, %q) = %q, %v; want %q, %v", c.q, c.args, c.m, got, ok, c.want, c.ok)
		}
	}
	if got := javaLambdaElement("java.util.Map", []string{"?K", "?V"}, "forEach", 1); got != "?V" {
		t.Errorf("Map.forEach value = %q", got)
	}
	if got := javaLambdaElement("java.util.List", []string{"?E"}, "forEach", 0); got != "?E" {
		t.Errorf("List.forEach element = %q", got)
	}
	if got := javaLambdaElement("java.util.concurrent.Executor", nil, "execute", 0); got != "" {
		t.Errorf("Executor.execute = %q", got)
	}
}
