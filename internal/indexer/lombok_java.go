package indexer

import (
	"fmt"
	"strings"

	sitter "github.com/smacker/go-tree-sitter"

	"github.com/anjanikumarjangid/codeweft/internal/store"
)

// Lombok writes members into the compiled class that the source never
// shows: getters, setters, constructors and builders. Calls of them
// (order.getTotal(), Order.builder().id(x).build()) resolve only if the
// index has them, so they are added as the symbols Lombok would generate,
// at the line of the field or annotation that asks for them, and with the
// field's type as a getter's result, so that chains type through.
//
//	@Getter, @Setter     on the class (every instance field) or on a field
//	@Data                getters, setters for non-final fields, and the
//	                     required-arguments constructor
//	@Value               getters and the all-arguments constructor
//	@With                withX(value) on the class or a field
//	@NoArgsConstructor, @RequiredArgsConstructor, @AllArgsConstructor
//	@Builder             builder(), a nested XBuilder with a method per
//	                     field, and build(); on a constructor or a static
//	                     method, the method per parameter, build() giving
//	                     what the method returns; builderClassName,
//	                     builderMethodName, buildMethodName, setterPrefix
//	                     and toBuilder are followed, and @Singular adds
//	                     the method per element
//	@SuperBuilder        as @Builder, the builder extending the superclass's
//	                     builder, its methods returning the builder they are
//	                     called on, so that a chain keeps the subclass
//	@Slf4j, @Log4j2, ... the log field of the logger the annotation names
//
// A member written out in the class wins: Lombok does not generate it.

// lombokField is an instance field as Lombok sees it.
type lombokField struct {
	name, typ, ref string // name, type as written, type reference
	gen            string // type reference with type arguments
	line           int
	final          bool // final and not initialized: a required argument
	nonNull        bool
	initialized    bool
	getter, setter bool // asked for on the field itself
	with           bool
	singular       bool // @Singular: a builder method per element too
}

// lombok adds the members Lombok generates for a class or record.
func (jf *javaFile) lombok(n *sitter.Node, name, qual string, members []*sitter.Node) {
	mods := modifiersOf(n)
	has := func(ann string) bool { _, ok := jf.annotation(mods, ann); return ok }
	data, value := has("Data"), has("Value")
	classGetter, classSetter, classWith := has("Getter") || data || value, has("Setter") || data, has("With")
	builder, superBuilder := has("Builder"), has("SuperBuilder")
	noArgs, allArgs := has("NoArgsConstructor"), has("AllArgsConstructor")
	required := has("RequiredArgsConstructor")
	if !(classGetter || classSetter || classWith || builder || superBuilder || noArgs || allArgs || required || data || value) {
		// Field-level @Getter/@Setter/@With, or @Builder on a member, only.
		if !jf.anyFieldLombok(members) {
			return
		}
	}
	declared := map[string]bool{} // methods written out, by name and arity
	ctors := 0
	var fields []lombokField
	for _, m := range members {
		switch m.Type() {
		case "method_declaration":
			declared[text(field(m, "name"), jf.src)+"/"+arity(field(m, "parameters"))] = true
		case "constructor_declaration", "compact_constructor_declaration":
			ctors++
		case "field_declaration":
			if hasModifier(m, jf.src, "static") {
				continue
			}
			fm := modifiersOf(m)
			_, fg := jf.annotation(fm, "Getter")
			_, fs := jf.annotation(fm, "Setter")
			_, fw := jf.annotation(fm, "With")
			_, nn := jf.annotation(fm, "NonNull")
			_, singular := jf.annotation(fm, "Singular")
			final := hasModifier(m, jf.src, "final") || value
			t := field(m, "type")
			for _, d := range namedChildren(m) {
				if d.Type() != "variable_declarator" {
					continue
				}
				fields = append(fields, lombokField{
					name: text(field(d, "name"), jf.src), typ: text(t, jf.src), ref: jf.typeRef(t), gen: jf.genericRef(t), line: line(d),
					final: final, nonNull: nn, initialized: field(d, "value") != nil,
					getter: fg, setter: fs, with: fw, singular: singular,
				})
			}
		}
	}
	if n.Type() == "record_declaration" {
		// A record has its accessors and canonical constructor already;
		// only a builder or withers are added.
		classGetter, classSetter, noArgs, allArgs, required, data, value = false, false, false, false, false, false, false
		for _, p := range namedChildren(field(n, "parameters")) {
			t := field(p, "type")
			fields = append(fields, lombokField{name: text(field(p, "name"), jf.src), typ: text(t, jf.src),
				ref: jf.typeRef(t), gen: jf.genericRef(t), line: line(p)})
		}
	}
	self := jf.nameRef(name)
	add := func(member, kind, sig, why string, ln int, arity, result string) {
		if declared[member+"/"+arity] {
			return
		}
		declared[member+"/"+arity] = true
		jf.res.Symbols = append(jf.res.Symbols, store.Symbol{
			File: jf.rel, Lang: "java", Package: jf.pkg, Name: member, Qualified: qual + "." + member, Kind: kind,
			Signature: sig, Doc: "Generated by Lombok (" + why + ").", StartLine: ln, EndLine: ln, Exported: true,
			Result: result, Arity: arity,
		})
	}
	for _, f := range fields {
		if f.name == "" {
			continue
		}
		cap := strings.ToUpper(f.name[:1]) + f.name[1:]
		if classGetter || f.getter {
			get := "get" + cap
			if f.typ == "boolean" {
				get = "is" + cap
			}
			add(get, "method", fmt.Sprintf("public %s %s()", f.typ, get), lombokWhy(f.getter, data, value, "@Getter"), f.line, "0", f.gen)
		}
		if (classSetter || f.setter) && !f.final {
			add("set"+cap, "method", fmt.Sprintf("public void set%s(%s %s)", cap, f.typ, f.name),
				lombokWhy(f.setter, data, false, "@Setter"), f.line, "1", "")
		}
		if (classWith || f.with) && !(f.final && f.initialized) {
			add("with"+cap, "method", fmt.Sprintf("public %s with%s(%s %s)", name, cap, f.typ, f.name), "@With", f.line, "1", self)
		}
	}
	// Constructors: Lombok's @Data and @Value add theirs only when the
	// class writes none.
	var req, all []lombokField
	for _, f := range fields {
		if f.final && f.initialized {
			continue
		}
		all = append(all, f)
		if f.final || f.nonNull {
			req = append(req, f)
		}
	}
	ctor := func(params []lombokField, why string) {
		var ps []string
		for _, f := range params {
			ps = append(ps, f.typ+" "+f.name)
		}
		add(name, "constructor", fmt.Sprintf("public %s(%s)", name, strings.Join(ps, ", ")), why, line(n), fmt.Sprint(len(params)), "")
	}
	if noArgs {
		ctor(nil, "@NoArgsConstructor")
	}
	if required || (data && ctors == 0 && !allArgs) {
		ctor(req, lombokWhy(required, data, false, "@RequiredArgsConstructor"))
	}
	if allArgs || (value && ctors == 0) || (builder && ctors == 0 && !noArgs && !required) {
		ctor(all, lombokWhy(allArgs, false, value, "@AllArgsConstructor"))
	}
	if builder || superBuilder {
		a, _ := jf.annotation(mods, "Builder")
		parent := ""
		if superBuilder {
			a, _ = jf.annotation(mods, "SuperBuilder")
			// The builder extends the superclass's, which Lombok names the
			// same way.
			if sc := field(n, "superclass"); sc != nil {
				if ts := namedChildren(sc); len(ts) > 0 {
					if ref := jf.typeRef(ts[0]); ref != "" {
						parent = ref + "." + ref[strings.LastIndexAny(ref, ".@~?^|")+1:] + "Builder"
					}
				}
			}
		}
		jf.builderOf(a, qual, name, self, all, line(n), superBuilder, parent, add)
	}
	// @Builder on a constructor or a static method: a method per parameter.
	for _, m := range members {
		if m.Type() != "constructor_declaration" && m.Type() != "method_declaration" {
			continue
		}
		a, ok := jf.annotation(modifiersOf(m), "Builder")
		if !ok {
			continue
		}
		var params []lombokField
		for _, p := range namedChildren(field(m, "parameters")) {
			if p.Type() != "formal_parameter" {
				continue
			}
			t := field(p, "type")
			_, singular := jf.annotation(modifiersOf(p), "Singular")
			params = append(params, lombokField{name: text(field(p, "name"), jf.src), typ: text(t, jf.src),
				ref: jf.typeRef(t), line: line(p), singular: singular})
		}
		built, builtName := self, name
		if m.Type() == "method_declaration" {
			t := field(m, "type")
			built, builtName = jf.genericRef(t), text(t, jf.src)
			if i := strings.IndexByte(builtName, '<'); i >= 0 {
				builtName = builtName[:i]
			}
			builtName = builtName[strings.LastIndex(builtName, ".")+1:]
			if builtName == "void" {
				builtName = "Void"
			}
		}
		jf.builderOf(a, qual, builtName, built, params, line(m), false, "", add)
	}
}

// builderOf adds a Lombok builder declared on class qual: the static method
// making it, the builder class (named after builtName unless the annotation
// names it), a method per field, the method building the value (built, a
// type reference), and toBuilder() when asked for. A @SuperBuilder's
// builder extends parent, the superclass's builder.
func (jf *javaFile) builderOf(a *sitter.Node, qual, builtName, built string, fields []lombokField, ln int, super bool,
	parent string, add func(member, kind, sig, why string, ln int, arity, result string)) {
	why := "@Builder"
	if super {
		why = "@SuperBuilder"
	}
	arg := func(key, def string) string {
		if a != nil && !super {
			if v := jf.annotationArg(a, key); v != "" {
				return v
			}
		}
		return def
	}
	b := arg("builderClassName", builtName+"Builder")
	method, build, prefix := arg("builderMethodName", "builder"), arg("buildMethodName", "build"), arg("setterPrefix", "")
	if super && a != nil {
		method, build, prefix = "builder", "build", ""
		if v := jf.annotationArg(a, "builderMethodName"); v != "" {
			method = v
		}
		if v := jf.annotationArg(a, "buildMethodName"); v != "" {
			build = v
		}
		if v := jf.annotationArg(a, "setterPrefix"); v != "" {
			prefix = v
		}
	}
	toBuilder := false
	if a != nil {
		if v := jf.annotationValue(a, "toBuilder"); v != nil && text(v, jf.src) == "true" {
			toBuilder = true
		}
	}
	bq := qual + "." + b
	bref := "^" + qual + "|" + b
	// A @SuperBuilder's methods return the builder they are called on ("=",
	// see javaGeneric), so a chain through the superclass's builder keeps
	// the subclass's builder, whose build() gives the subclass.
	ret := bref
	if super {
		ret = "="
	}
	add(method, "method", fmt.Sprintf("public static %s %s()", b, method), why, ln, "0", bref)
	if toBuilder {
		add("toBuilder", "method", fmt.Sprintf("public %s toBuilder()", b), why+" with toBuilder", ln, "0", bref)
	}
	member := func(name, sig string, ln int, arity, result string) {
		jf.res.Symbols = append(jf.res.Symbols, store.Symbol{
			File: jf.rel, Lang: "java", Package: jf.pkg, Name: name, Qualified: bq + "." + name, Kind: "method",
			Signature: sig, Doc: "Generated by Lombok (" + why + ").", StartLine: ln, EndLine: ln, Exported: true,
			Result: result, Arity: arity,
		})
	}
	jf.res.Symbols = append(jf.res.Symbols, store.Symbol{
		File: jf.rel, Lang: "java", Package: jf.pkg, Name: b, Qualified: bq, Kind: "class",
		Signature: "public static class " + b, Doc: "Generated by Lombok (" + why + "): builds a " + builtName + ".",
		StartLine: ln, EndLine: ln, Exported: true,
	})
	if parent != "" {
		jf.res.Supertypes = append(jf.res.Supertypes, store.Supertype{Owner: bq, Kind: store.SuperExtends, TypeRef: parent})
	}
	withPrefix := func(name string) string {
		if prefix == "" {
			return name
		}
		return prefix + strings.ToUpper(name[:1]) + name[1:]
	}
	for _, f := range fields {
		if f.name == "" {
			continue
		}
		setter := withPrefix(f.name)
		member(setter, fmt.Sprintf("public %s %s(%s %s)", b, setter, f.typ, f.name), f.line, "1", ret)
		if f.singular {
			one := singularOf(f.name)
			if adder := withPrefix(one); adder != setter {
				member(adder, fmt.Sprintf("public %s %s(%s)", b, adder, one), f.line, "1+", ret)
			}
			clear := "clear" + strings.ToUpper(f.name[:1]) + f.name[1:]
			member(clear, fmt.Sprintf("public %s %s()", b, clear), f.line, "0", ret)
		}
	}
	member(build, fmt.Sprintf("public %s %s()", builtName, build), ln, "0", built)
}

// singularOf is the name Lombok's @Singular gives one element of a
// collection: items -> item, entries -> entry, boxes -> box.
func singularOf(name string) string {
	switch {
	case strings.HasSuffix(name, "ies") && len(name) > 3:
		return name[:len(name)-3] + "y"
	case strings.HasSuffix(name, "sses") || strings.HasSuffix(name, "xes") || strings.HasSuffix(name, "ches"):
		return name[:len(name)-2]
	case strings.HasSuffix(name, "s") && len(name) > 1:
		return name[:len(name)-1]
	}
	return name
}

// loggers are Lombok's logging annotations and the type of the log field
// each adds.
var loggers = []struct{ ann, ref string }{
	{"Slf4j", "@org.slf4j.Logger"}, {"XSlf4j", "@org.slf4j.ext.XLogger"},
	{"Log4j2", "@org.apache.logging.log4j.Logger"}, {"Log4j", "@org.apache.log4j.Logger"},
	{"CommonsLog", "@org.apache.commons.logging.Log"}, {"JBossLog", "@org.jboss.logging.Logger"},
	{"Flogger", "@com.google.common.flogger.FluentLogger"}, {"Log", "@java.util.logging.Logger"},
}

// lombokLog adds the static log field a Lombok logging annotation (@Slf4j,
// @Log4j2, ...) generates, so that log.info(...) is a call into the logging
// library.
func (jf *javaFile) lombokLog(n *sitter.Node, qual string, fields map[string]string) {
	if _, declared := fields["log"]; declared {
		return
	}
	for _, l := range loggers {
		a, ok := jf.annotation(modifiersOf(n), l.ann)
		if !ok {
			continue
		}
		if name := text(field(a, "name"), jf.src); strings.Contains(name, ".") && !strings.HasPrefix(name, "lombok.") {
			continue // another library's annotation of that name
		}
		if l.ann == "Log" && !jf.lombokImported("Log") {
			continue // @Log is a common name: only Lombok's
		}
		fields["log"] = l.ref
		jf.res.Fields = append(jf.res.Fields, store.Field{Owner: qual, Name: "log", TypeRef: l.ref})
		return
	}
}

// lombokImported reports whether the file imports Lombok's annotation name
// (lombok.extern.java.Log) or all of its package.
func (jf *javaFile) lombokImported(name string) bool {
	return strings.HasPrefix(jf.imports[name], "lombok.")
}

// anyFieldLombok reports whether a field of the class asks Lombok for an
// accessor.
func (jf *javaFile) anyFieldLombok(members []*sitter.Node) bool {
	for _, m := range members {
		if m.Type() == "constructor_declaration" || m.Type() == "method_declaration" {
			if _, ok := jf.annotation(modifiersOf(m), "Builder"); ok {
				return true
			}
			continue
		}
		if m.Type() != "field_declaration" {
			continue
		}
		for _, a := range []string{"Getter", "Setter", "With"} {
			if _, ok := jf.annotation(modifiersOf(m), a); ok {
				return true
			}
		}
	}
	return false
}

// lombokWhy names the annotation a member comes from.
func lombokWhy(onField, data, value bool, ann string) string {
	switch {
	case onField:
		return ann + " on the field"
	case data:
		return "@Data"
	case value:
		return "@Value"
	}
	return ann
}
