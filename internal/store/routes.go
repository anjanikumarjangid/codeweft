package store

import (
	"path"
	"regexp"
	"strings"
)

// JavaConstKey prefixes the property under which a Java String constant
// is stored: "java:com.shop.Paths.ORDERS".
const JavaConstKey = "java:"

// JavaConstRef is a reference to a Java String constant of another class,
// as the parser writes it into a string it evaluates: the class reference
// (as typeByRef reads it, or "=" and the qualified name of the class
// itself, whose supertypes may declare it) and the constant's name.
func JavaConstRef(classRef, name string) string {
	return "${java.const|" + classRef + "|" + name + "}"
}

var slashes = regexp.MustCompile(`/{2,}`)

var javaConstRef = regexp.MustCompile(`\$\{java\.const\|([^}]*)\|([A-Za-z_][A-Za-z0-9_]*)\}`)

// expandJava replaces references to Java constants of other classes with
// their values; one that cannot be resolved becomes "*", an unknown part.
func (s *Store) expandJava(str string, props properties, cache map[string]string) string {
	str, _ = s.expandJavaKnown(str, props, cache)
	return str
}

// expandJavaKnown is expandJava, also reporting whether every constant was
// resolved.
func (s *Store) expandJavaKnown(str string, props properties, cache map[string]string) (string, bool) {
	known := true
	for pass := 0; pass < 5 && strings.Contains(str, "${java.const|"); pass++ {
		str = javaConstRef.ReplaceAllStringFunc(str, func(m string) string {
			v, ok := cache[m]
			if !ok {
				sub := javaConstRef.FindStringSubmatch(m)
				v = s.javaConst(sub[1], sub[2], props)
				cache[m] = v
			}
			if v == "*" {
				known = false
			}
			return v
		})
	}
	return str, known && !strings.Contains(str, "${java.const|")
}

// javaConst returns the value of constant name of the class a reference
// names, or of the nearest of its supertypes declaring it; "*" if unknown.
func (s *Store) javaConst(ref, name string, props properties) string {
	var class string
	if q, ok := strings.CutPrefix(ref, "="); ok {
		class = q
	} else if q, ok := s.typeByRef(ref); ok {
		class = q
	} else {
		return "*"
	}
	if c := props[JavaConstKey+class+"."+name]; len(c) > 0 {
		return c[0].value
	}
	var id int64
	if s.db.QueryRow(`SELECT id FROM symbols WHERE qualified = ? ORDER BY id LIMIT 1`, class).Scan(&id) != nil {
		return "*"
	}
	sups, err := s.Supertypes(id, 5)
	if err != nil {
		return "*"
	}
	for _, sup := range sups {
		if c := props[JavaConstKey+sup.Qualified+"."+name]; len(c) > 0 {
			return c[0].value
		}
	}
	return "*"
}

// servletPrefix is the path Spring Boot serves a service's routes under,
// from the configuration nearest to dir: the context path (Boot 2+, and
// Boot 1's server.context-path) and the dispatcher servlet's path, or
// WebFlux's base path.
func servletPrefix(props properties, dir string) string {
	if props == nil {
		return ""
	}
	get := func(keys ...string) string {
		for _, k := range keys {
			if v, ok := props.scoped(k, dir); ok {
				return strings.TrimSpace(props.expand(v, dir))
			}
		}
		return ""
	}
	prefix := joinPath(get("server.servlet.context-path", "server.context-path"), get("spring.mvc.servlet.path"))
	if prefix == "" {
		prefix = get("spring.webflux.base-path")
	}
	if strings.Contains(prefix, "${") {
		return ""
	}
	return prefix
}

// joinPath joins URL path parts with single slashes; "" for none.
func joinPath(parts ...string) string {
	var segs []string
	for _, p := range parts {
		if p = strings.Trim(strings.TrimSpace(p), "/"); p != "" {
			segs = append(segs, p)
		}
	}
	if len(segs) == 0 {
		return ""
	}
	return "/" + strings.Join(segs, "/")
}

// javaRoute completes a Java route as written: constants of other classes
// resolved, and the service's servlet prefix in front of it.
func (s *Store) javaRoute(route, file string, props properties, cache map[string]string) string {
	if strings.Contains(route, "${java.const|") {
		// Parts joined before they were known can leave doubled slashes.
		route = slashes.ReplaceAllString(s.expandJava(route, props, cache), "/")
	}
	if prefix := servletPrefix(props, path.Dir(file)); prefix != "" {
		route = joinPath(prefix, route)
		if route == "" {
			route = "/"
		}
	}
	return route
}

// serviceName is the name a service gives itself in its configuration
// (spring.application.name), nearest to dir; "" when none is set.
func serviceName(props properties, dir string) string {
	if props == nil {
		return ""
	}
	v, ok := props.scoped("spring.application.name", dir)
	if !ok {
		return ""
	}
	v = strings.TrimSpace(props.expand(v, dir))
	if strings.Contains(v, "${") {
		return ""
	}
	return v
}

// scoped looks a key up like lookup, but only in configuration that
// belongs to the code in dir: a file of the module dir is in (the
// directory holding its src/main/resources, else the file's own
// directory, or the repository root), never a sibling module's. A
// service's context path or name is not another service's.
func (p properties) scoped(key, dir string) (string, bool) {
	best, bestDepth, found := property{}, -1, false
	for _, c := range p[key] {
		owner := configOwner(c.dir)
		if owner != "." && owner != "" && dir != owner && !strings.HasPrefix(dir, owner+"/") {
			continue
		}
		depth := strings.Count(owner, "/")
		if owner != "." && owner != "" {
			depth++
		}
		if depth > bestDepth || (depth == bestDepth && c.profile == "" && best.profile != "") {
			best, bestDepth, found = c, depth, true
		}
	}
	return best.value, found
}

// configOwner is the directory whose code a configuration file in dir
// configures: the module of a Maven or Gradle layout (orders/src/main/
// resources -> orders), else dir itself.
func configOwner(dir string) string {
	for _, marker := range []string{"/src/main/resources", "/src/test/resources"} {
		if i := strings.Index(dir, marker); i >= 0 {
			return dir[:i]
		}
	}
	if strings.HasPrefix(dir, "src/main/resources") || strings.HasPrefix(dir, "src/test/resources") {
		return "."
	}
	return dir
}
