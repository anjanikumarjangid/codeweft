package indexer

import (
	"regexp"
	"strconv"
	"strings"

	sitter "github.com/smacker/go-tree-sitter"
)

// Java generics. A value taken out of an Optional<User>, a List<Node> or a
// Map<String, Order> has the type of the type argument, and so has the
// parameter of a lambda passed to forEach, map or ifPresent. Without type
// arguments, optional.get().getName() and articles.forEach(a ->
// a.setFavorited(true)) call a method on a value of unknown type, which
// only a unique method name resolves.
//
// So the type references of declared locals, fields and method results
// carry their type arguments, written after the type in angle brackets:
//
//	@java.util.Optional<^shop.Orders|User>
//	@java.util.Map<^shop.Orders|String,@java.util.List<^shop.Orders|Line>>
//
// A type variable of the class being parsed is written #INDEX=BOUND, so
// that a method's result (List<T> getData() in CursorPager<T extends
// Node>) takes the receiver's type argument (CursorPager<ArticleData>),
// and its bound when the receiver has none. Plain references (type_ref of
// fields, a typed call's receiver) stay without them: the resolver's
// typeRef drops what follows the type.
//
// The resolver then works out the result of the standard library's
// container methods (javaContainerCall) and the type of a lambda
// parameter (["e", RECEIVER, METHOD, INDEX]).

// genericRef is typeRef with type arguments, and class type variables as
// #INDEX=BOUND.
func (jf *javaFile) genericRef(n *sitter.Node) string {
	if n == nil {
		return ""
	}
	switch n.Type() {
	case "type_identifier":
		if v, ok := jf.classVars[text(n, jf.src)]; ok {
			return v
		}
	case "generic_type":
		base := jf.typeRef(n)
		kids := namedChildren(n)
		if base == "" || len(kids) < 2 || kids[len(kids)-1].Type() != "type_arguments" {
			return base
		}
		var args []string
		for _, a := range namedChildren(kids[len(kids)-1]) {
			if a.Type() == "wildcard" { // ? extends T: T; ? super T and ?: unknown
				ks := namedChildren(a)
				if len(ks) == 0 || strings.Contains(text(a, jf.src), "super") {
					args = append(args, "")
					continue
				}
				a = ks[len(ks)-1]
			}
			args = append(args, jf.genericRef(a))
		}
		return base + "<" + strings.Join(args, ",") + ">"
	}
	return jf.typeRef(n)
}

// setClassVars makes the type parameters a class declares its class type
// variables, while fn runs; a method's own type parameters hide them.
func (jf *javaFile) setClassVars(n *sitter.Node, method bool, fn func()) {
	saved := jf.classVars
	vars := map[string]string{}
	if method {
		for k, v := range saved {
			vars[k] = v
		}
	}
	if tps := field(n, "type_parameters"); tps != nil {
		i := 0
		for _, tp := range namedChildren(tps) {
			for _, c := range namedChildren(tp) {
				if c.Type() == "type_identifier" || c.Type() == "identifier" {
					name := text(c, jf.src)
					if method {
						delete(vars, name)
					} else {
						vars[name] = "#" + strconv.Itoa(i) + "=" + jf.typeVars[name]
					}
					i++
					break
				}
			}
		}
	}
	jf.classVars = vars
	fn()
	jf.classVars = saved
}

// lambdaElements types the parameters of a lambda passed to a method,
// without declared types, after the receiver: the elements of a
// collection, stream or Optional; the keys and values of a map. The
// resolver decides from the receiver's type and the method.
func (jf *javaFile) lambdaElements(lambda *sitter.Node, owner string, locals, fields map[string]string) {
	args := lambda.Parent()
	if args == nil || args.Type() != "argument_list" {
		return
	}
	call := args.Parent()
	if call == nil || call.Type() != "method_invocation" || field(call, "object") == nil {
		return
	}
	var params []*sitter.Node
	switch p := field(lambda, "parameters"); {
	case p == nil:
		return
	case p.Type() == "identifier":
		params = []*sitter.Node{p}
	case p.Type() == "inferred_parameters":
		params = namedChildren(p)
	default:
		return // declared types: recorded as parameters
	}
	recv := jf.javaExpr(field(call, "object"), owner, locals, fields, 0)
	m := text(field(call, "name"), jf.src)
	for i, p := range params {
		x := text(p, jf.src)
		delete(locals, x)
		delete(jf.genLocals, x)
		if recv == nil {
			delete(jf.exprLocals, x)
			continue
		}
		jf.exprLocals[x] = []any{"e", recv, m, i}
	}
}

// declared records a local declared with a type (n) or, for var, with the
// value it is initialized with or iterates over.
func (jf *javaFile) declared(x string, typ *sitter.Node, value any) {
	delete(jf.exprLocals, x)
	delete(jf.genLocals, x)
	if g := jf.genericRef(typ); strings.ContainsAny(g, "<#") {
		jf.genLocals[x] = g
	}
	if value != nil {
		jf.exprLocals[x] = value
	}
}

// Resolver side.

// Container types of the standard library and common frameworks by simple
// name: what holds one element type, and maps (keys and values).
var (
	javaSingle = wordSet(`Optional Stream List ArrayList LinkedList CopyOnWriteArrayList Collection AbstractList
		Set HashSet LinkedHashSet TreeSet SortedSet NavigableSet EnumSet Iterable Iterator ListIterator Queue Deque
		ArrayDeque PriorityQueue BlockingQueue LinkedBlockingQueue ArrayBlockingQueue Vector Stack Supplier Future
		CompletableFuture CompletionStage Mono Flux Page Slice AtomicReference ThreadLocal Callable ResponseEntity
		HttpEntity`)
	javaKeyed = wordSet(`Map HashMap LinkedHashMap TreeMap SortedMap NavigableMap ConcurrentHashMap ConcurrentMap
		EnumMap Hashtable IdentityHashMap WeakHashMap Entry`)
	// What returns the element.
	javaElementOf = map[string]map[string]bool{
		"Optional": wordSet(`get orElse orElseThrow orElseGet`),
		"Iterator": wordSet(`next`), "ListIterator": wordSet(`next previous`),
		"Supplier": wordSet(`get`), "Callable": wordSet(`call`), "Future": wordSet(`get`),
		"CompletableFuture": wordSet(`get join getNow`), "Mono": wordSet(`block`), "Flux": wordSet(`blockFirst blockLast`),
		"AtomicReference": wordSet(`get getAndSet getPlain getAcquire`), "ThreadLocal": wordSet(`get`),
		"ResponseEntity": wordSet(`getBody`), "HttpEntity": wordSet(`getBody`),
		"List": wordSet(`get getFirst getLast removeFirst removeLast`), "Vector": wordSet(`get firstElement lastElement elementAt`),
		"Stack":     wordSet(`get peek pop push`),
		"Queue":     wordSet(`peek poll element remove`),
		"Deque":     wordSet(`peek poll element pop peekFirst peekLast pollFirst pollLast getFirst getLast removeFirst removeLast`),
		"SortedSet": wordSet(`first last`), "NavigableSet": wordSet(`first last floor ceiling higher lower pollFirst pollLast`),
	}
	// Classes taking the element methods of an interface they implement.
	javaElementLike = map[string]string{
		"ArrayList": "List", "LinkedList": "Deque", "CopyOnWriteArrayList": "List", "AbstractList": "List",
		"ArrayDeque": "Deque", "PriorityQueue": "Queue", "BlockingQueue": "Queue", "LinkedBlockingQueue": "Deque",
		"ArrayBlockingQueue": "Queue", "TreeSet": "NavigableSet",
	}
	// Methods giving a stream of the same elements.
	javaSameStream = wordSet(`stream parallelStream filter sorted distinct limit skip peek unordered sequential parallel
		takeWhile dropWhile onClose`)
	// Methods whose lambda's parameters are all elements.
	javaElementLambdas = wordSet(`forEach map filter anyMatch allMatch noneMatch peek flatMap mapToInt mapToLong
		mapToDouble mapToObj ifPresent ifPresentOrElse removeIf takeWhile dropWhile forEachOrdered sorted sort reduce
		max min thenApply thenAccept thenCompose whenComplete doOnNext doOnSuccess subscribe flatMapMany
		flatMapIterable concatMap switchMap collectList filterWhen handle for`)
)

// javaContainerSimple returns a container type's simple name and the
// container whose element methods it has.
func javaContainerSimple(q string) (string, string) {
	name := q[strings.LastIndexByte(q, '.')+1:]
	if like, ok := javaElementLike[name]; ok {
		return name, like
	}
	return name, name
}

// javaContainerCall returns the type reference (with type arguments) of
// what method m returns on a container q with type arguments args, and
// whether it is known.
func javaContainerCall(q string, args []string, m string) (string, bool) {
	name, like := javaContainerSimple(q)
	arg := func(i int) string {
		if i < len(args) {
			return args[i]
		}
		return ""
	}
	of := func(container string, a ...string) string { return "@" + container + "<" + strings.Join(a, ",") + ">" }
	switch {
	case javaSingle[name]:
		a := arg(0)
		switch {
		case javaElementOf[like][m]:
			return a, a != ""
		case name == "Optional" && (m == "filter" || m == "or"):
			return of("java.util.Optional", a), true
		case name == "Optional" && m == "stream":
			return of("java.util.stream.Stream", a), true
		case name == "Optional":
			return "", false
		case (name == "Mono" || name == "Flux") && (m == "filter" || m == "doOnNext" || m == "doOnSuccess" ||
			m == "cache" || m == "log" || m == "onErrorResume" || m == "switchIfEmpty" || m == "defaultIfEmpty"):
			return of("reactor.core.publisher."+name, a), true
		case name == "Flux" && m == "collectList":
			return of("reactor.core.publisher.Mono", of("java.util.List", a)), true
		case name == "Mono" || name == "Flux":
			return "", false
		case (name == "Page" || name == "Slice") && m == "getContent":
			return of("java.util.List", a), true
		case javaSameStream[m]:
			return of("java.util.stream.Stream", a), true
		case m == "findFirst" || m == "findAny" || m == "max" || m == "min":
			return of("java.util.Optional", a), true
		case m == "toList":
			return of("java.util.List", a), true
		case m == "iterator":
			return of("java.util.Iterator", a), true
		case m == "listIterator":
			return of("java.util.ListIterator", a), true
		case m == "subList" || m == "reversed":
			return of("java.util.List", a), true
		}
	case javaKeyed[name]:
		k, v := arg(0), arg(1)
		switch m {
		case "getKey", "firstKey", "lastKey", "floorKey", "ceilingKey", "higherKey", "lowerKey":
			return k, k != ""
		case "getValue", "setValue", "get", "getOrDefault", "remove", "put", "putIfAbsent", "computeIfAbsent",
			"computeIfPresent", "compute", "merge", "replace":
			return v, v != ""
		case "values":
			return of("java.util.Collection", v), true
		case "keySet", "navigableKeySet":
			return of("java.util.Set", k), true
		case "entrySet":
			return of("java.util.Set", of("java.util.Map.Entry", k, v)), true
		case "firstEntry", "lastEntry", "floorEntry", "ceilingEntry", "higherEntry", "lowerEntry", "pollFirstEntry",
			"pollLastEntry":
			return of("java.util.Map.Entry", k, v), true
		}
	}
	return "", false
}

// javaLambdaElement returns the type reference of the index-th parameter of
// a lambda passed to method m of a container q with type arguments args.
func javaLambdaElement(q string, args []string, m string, index int) string {
	name, _ := javaContainerSimple(q)
	switch {
	case javaSingle[name] && javaElementLambdas[m] && len(args) > 0:
		if m == "ifPresentOrElse" || m == "whenComplete" || m == "handle" {
			if index > 0 {
				return ""
			}
		}
		return args[0]
	case javaKeyed[name] && len(args) == 2:
		switch m {
		case "forEach", "replaceAll", "computeIfPresent", "compute":
			if index < 2 {
				return args[index]
			}
		case "computeIfAbsent":
			if index == 0 {
				return args[0]
			}
		}
	}
	return ""
}

// splitGeneric splits a type reference into the type and its type
// arguments.
func splitGeneric(ref string) (string, []string) {
	i := strings.IndexByte(ref, '<')
	if i < 0 || !strings.HasSuffix(ref, ">") {
		return ref, nil
	}
	var args []string
	depth, start := 0, i+1
	inner := ref[:len(ref)-1]
	for j := i + 1; j < len(inner); j++ {
		switch inner[j] {
		case '<':
			depth++
		case '>':
			depth--
		case ',':
			if depth == 0 {
				args = append(args, inner[start:j])
				start = j + 1
			}
		}
	}
	return ref[:i], append(args, inner[start:])
}

var classVarRef = regexp.MustCompile(`#(\d+)=([^,<>]*)`)

// substituteVars replaces class type variables in a method's result with
// the receiver's type arguments, or their bound where it has none.
func substituteVars(ref string, args []string) string {
	if !strings.Contains(ref, "#") {
		return ref
	}
	return classVarRef.ReplaceAllStringFunc(ref, func(s string) string {
		m := classVarRef.FindStringSubmatch(s)
		if i, err := strconv.Atoi(m[1]); err == nil && i < len(args) && args[i] != "" {
			return args[i]
		}
		return m[2]
	})
}

// Library methods named after the type declaring them, as javac does, where
// that type is the same in every version of the library: a call of stream()
// on a List is Collection.stream, save() on a Spring Data repository is
// CrudRepository.save.
var (
	javaCollections = wordSet(`List ArrayList LinkedList CopyOnWriteArrayList Collection AbstractList Set HashSet
		LinkedHashSet TreeSet SortedSet NavigableSet EnumSet Queue Deque ArrayDeque PriorityQueue Vector Stack`)
	javaIterables    = wordSet(`List Set Collection Queue Deque SortedSet NavigableSet`)
	springRepository = wordSet(`Repository CrudRepository ListCrudRepository PagingAndSortingRepository
		ListPagingAndSortingRepository JpaRepository MongoRepository ReactiveCrudRepository ReactiveMongoRepository
		ReactiveSortingRepository R2dbcRepository CassandraRepository ElasticsearchRepository`)
	crudOnly = wordSet(`save findById existsById count deleteById delete deleteAllById`)
)

// javaDeclaring renames an external reference (java.util.List.stream) after
// the library type declaring the method, when that is known.
func javaDeclaring(ref string) string {
	i := strings.LastIndexByte(ref, '.')
	if i < 0 {
		return ref
	}
	owner, m := ref[:i], ref[i+1:]
	pkg, name := "", owner
	if j := strings.LastIndexByte(owner, '.'); j >= 0 {
		pkg, name = owner[:j], owner[j+1:]
	}
	switch {
	case pkg == "java.util" && javaCollections[name] && (m == "stream" || m == "parallelStream"):
		return "java.util.Collection." + m
	case pkg == "java.util" && javaIterables[name] && m == "forEach":
		return "java.lang.Iterable.forEach"
	case strings.HasPrefix(pkg, "org.springframework.data.") && springRepository[name] && crudOnly[m]:
		return "org.springframework.data.repository.CrudRepository." + m
	}
	return ref
}
