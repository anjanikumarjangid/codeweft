package store

import (
	"database/sql"
	"strconv"
	"strings"
	"unicode"
)

const selectSymbol = `SELECT s.id, f.path, f.lang, s.package, s.name, s.qualified, s.kind,
	s.signature, s.doc, s.start_line, s.end_line, s.exported, f.generated, s.body
	FROM symbols s JOIN files f ON f.id = s.file_id`

func scanSymbols(rows *sql.Rows) ([]Symbol, error) {
	defer rows.Close()
	var out []Symbol
	for rows.Next() {
		var s Symbol
		if err := rows.Scan(&s.ID, &s.File, &s.Lang, &s.Package, &s.Name, &s.Qualified, &s.Kind,
			&s.Signature, &s.Doc, &s.StartLine, &s.EndLine, &s.Exported, &s.Generated, &s.Body); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// SearchOptions narrows a search.
type SearchOptions struct {
	Limit int
	Kind  string // optional: func, method, struct, interface, class, ...
	Lang  string // optional: go, java, python
	Path  string // optional: only files under this path prefix
}

// Search runs a ranked keyword search over symbol names, signatures and docs.
// Each word is matched as a stemmed prefix. Results matching all words come
// first; if nothing matches all of them, it falls back to matching any word.
func (s *Store) Search(query string, opts SearchOptions) ([]Symbol, error) {
	words := ftsWords(query)
	if len(words) == 0 {
		return nil, nil
	}
	syms, err := s.search(words, true, opts)
	if err != nil || len(syms) > 0 || len(words) == 1 {
		return syms, err
	}
	return s.search(words, false, opts)
}

func (s *Store) search(words []string, all bool, opts SearchOptions) ([]Symbol, error) {
	if opts.Limit <= 0 {
		opts.Limit = 10
	}
	var q, rank string
	var args []any
	if s.db.d == postgresDialect {
		// Each word matches as a prefix, either verbatim (names) or stemmed
		// (docs), mirroring the two configurations the vector is built with.
		join := " && "
		if !all {
			join = " || "
		}
		prefix := make([]string, len(words))
		exact := make([]string, len(words))
		for i, w := range words {
			prefix[i] = `(to_tsquery('simple', ?) || to_tsquery('english', ?))`
			args = append(args, w+":*", w+":*")
		}
		for i, w := range words {
			exact[i] = `to_tsquery('simple', ?)`
			args = append(args, w)
		}
		q = selectSymbol + ` JOIN symbols_fts ON symbols_fts.id = s.id
		JOIN (SELECT ` + strings.Join(prefix, join) + ` AS q, ` + strings.Join(exact, join) + ` AS e) tq ON TRUE
		WHERE symbols_fts.doc @@ tq.q`
		// A name equal to a search word first, then names starting with
		// one, shortest first, then overall relevance. Names carry weight A
		// in the vector, so a rank over A alone tells name matches apart.
		rank = `ts_rank('{0,0,0,1}', symbols_fts.doc, tq.e) DESC,
			ts_rank('{0,0,0,1}', symbols_fts.doc, tq.q) DESC,
			CASE WHEN ts_rank('{0,0,0,1}', symbols_fts.doc, tq.q) > 0 THEN length(s.name) ELSE 0 END,
			ts_rank(symbols_fts.doc, tq.q, 1) DESC`
	} else {
		terms := make([]string, len(words))
		for i, w := range words {
			terms[i] = `"` + w + `"*`
		}
		join := " "
		if !all {
			join = " OR "
		}
		q = selectSymbol + ` JOIN symbols_fts ON symbols_fts.rowid = s.id
		WHERE symbols_fts MATCH ?`
		args = append(args, strings.Join(terms, join))
		// Weight names above split name words, then signatures, then docs.
		rank = `bm25(symbols_fts, 10.0, 5.0, 4.0, 2.0, 1.0)`
	}
	if opts.Kind != "" {
		q += ` AND s.kind = ?`
		args = append(args, opts.Kind)
	}
	if opts.Lang != "" {
		q += ` AND f.lang = ?`
		args = append(args, opts.Lang)
	}
	if opts.Path != "" {
		q += ` AND f.path LIKE ? ESCAPE '\'`
		args = append(args, escapeLike(strings.TrimPrefix(opts.Path, "./"))+"%")
	}
	// Hand-written code first, then by relevance.
	q += ` ORDER BY f.generated, ` + rank + `, s.qualified LIMIT ?`
	args = append(args, opts.Limit)
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	return scanSymbols(rows)
}

// Lookup finds symbols by exact qualified name (pkg.Name or pkg.Type.Method),
// falling back to an exact short name, then a qualified-name suffix.
func (s *Store) Lookup(name string) ([]Symbol, error) {
	syms, _, err := s.LookupAll(name, 20)
	return syms, err
}

// LookupAll is Lookup with an explicit limit. It also returns how many
// symbols matched in total, so callers can say when a list was cut short.
func (s *Store) LookupAll(name string, limit int) ([]Symbol, int, error) {
	queries := []struct {
		where string
		arg   string
	}{
		{`s.qualified = ?`, name},
		{`s.name = ?`, name},
		{`s.qualified LIKE ? ESCAPE '\'`, "%." + escapeLike(name)},
	}
	for _, q := range queries {
		var total int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM symbols s WHERE `+q.where, q.arg).Scan(&total); err != nil {
			return nil, 0, err
		}
		if total == 0 {
			continue
		}
		rows, err := s.db.Query(selectSymbol+` WHERE `+q.where+` ORDER BY s.qualified, s.id LIMIT ?`, q.arg, limit)
		if err != nil {
			return nil, 0, err
		}
		syms, err := scanSymbols(rows)
		return syms, total, err
	}
	return nil, 0, nil
}

// SameName reports whether all symbols share one qualified name, as Java
// overloads do. Callers can then treat them as a single symbol.
func SameName(syms []Symbol) bool {
	for _, s := range syms[1:] {
		if s.Qualified != syms[0].Qualified {
			return false
		}
	}
	return len(syms) > 0
}

// All returns every symbol ordered by file and line. Used by tests and export.
func (s *Store) All() ([]Symbol, error) {
	rows, err := s.db.Query(selectSymbol + ` ORDER BY f.path, s.start_line, s.qualified, s.id`)
	if err != nil {
		return nil, err
	}
	return scanSymbols(rows)
}

// Ref is one end of a call edge, as seen from a symbol.
type Ref struct {
	ID         int64  `json:"-"`
	Qualified  string `json:"qualified"`
	Kind       string `json:"kind,omitempty"`
	Location   string `json:"location,omitempty"` // file:line of the symbol
	CallLine   int    `json:"call_line"`          // line of the call site
	CallFile   string `json:"call_file"`          // file of the call site
	External   bool   `json:"external,omitempty"`
	Confidence string `json:"confidence"`
	Repo       string `json:"repo,omitempty"` // in a workspace, the repository of the symbol
	// Via, on a caller, is the interface or superclass method the call
	// names: the caller calls it, and the symbol implements or overrides it,
	// as when a Spring service is injected by its interface.
	Via string `json:"via,omitempty"`
}

// Callees returns what the symbol calls, internal first.
func (s *Store) Callees(id int64, includeExternal bool) ([]Ref, error) {
	q := `SELECT COALESCE(t.id, 0), COALESCE(t.qualified, e.to_ref), COALESCE(t.kind, ''),
		COALESCE(tf.path || ':' || t.start_line, ''), e.line, ff.path, e.to_id IS NULL, e.confidence
		FROM edges e
		JOIN symbols fr ON fr.id = e.from_id JOIN files ff ON ff.id = fr.file_id
		LEFT JOIN symbols t ON t.id = e.to_id LEFT JOIN files tf ON tf.id = t.file_id
		WHERE e.from_id = ?`
	if !includeExternal {
		q += ` AND e.to_id IS NOT NULL`
	}
	q += ` ORDER BY e.to_id IS NULL, e.line, e.id`
	return s.refs(q, id)
}

// Callers returns the symbols that call the given symbol, and, for a
// method, those calling an interface or superclass method it implements or
// overrides: a call through an injected interface reaches the
// implementation at run time, though the code names only the interface.
// Those come after the direct callers, with Via set.
func (s *Store) Callers(id int64) ([]Ref, error) {
	const q = `SELECT fr.id, fr.qualified, fr.kind, ff.path || ':' || fr.start_line,
		e.line, ff.path, 0, e.confidence
		FROM edges e JOIN symbols fr ON fr.id = e.from_id JOIN files ff ON ff.id = fr.file_id
		WHERE e.to_id = ? ORDER BY ff.path, e.line, e.id`
	out, err := s.refs(q, id)
	if err != nil {
		return nil, err
	}
	supers, err := s.supersOf(id)
	if err != nil {
		return nil, err
	}
	// The method itself is no caller through its supers: its own
	// super.save() call reaches the parent's code, not itself again.
	self := map[int64]bool{id: true}
	seen := map[string]bool{}
	for _, r := range out {
		seen[r.Qualified] = true
	}
	for _, sup := range supers {
		var name string
		if err := s.db.QueryRow(`SELECT qualified FROM symbols WHERE id = ?`, sup).Scan(&name); err != nil {
			return nil, err
		}
		refs, err := s.refs(q, sup)
		if err != nil {
			return nil, err
		}
		for _, r := range refs {
			if !seen[r.Qualified] && !self[r.ID] {
				seen[r.Qualified] = true
				r.Via = name
				out = append(out, r)
			}
		}
	}
	return out, nil
}

// maxBridge bounds how many levels of interfaces and superclasses are
// followed from a method.
const maxBridge = 5

// supersOf returns the methods that method id implements or overrides, up
// to maxBridge levels up, nearest first; none for anything but a method.
func (s *Store) supersOf(id int64) ([]int64, error) {
	seen := map[int64]bool{id: true}
	var out []int64
	level := []int64{id}
	for i := 0; i < maxBridge && len(level) > 0; i++ {
		ups, err := s.superMethods(level)
		if err != nil {
			return nil, err
		}
		var next []int64
		for _, m := range level {
			for _, up := range ups[m] {
				if !seen[up] {
					seen[up] = true
					out = append(out, up)
					next = append(next, up)
				}
			}
		}
		level = next
	}
	return out, nil
}

// superMethods maps each method among ids to the methods of the same name,
// and the same number of parameters where both are known, declared on the
// types its type directly implements or extends (Go embedding aside).
func (s *Store) superMethods(ids []int64) (map[int64][]int64, error) {
	out := map[int64][]int64{}
	err := s.inChunks(ids, `SELECT m.id, sm.id FROM symbols m
		JOIN symbols t ON t.qualified = substr(m.qualified, 1, length(m.qualified) - length(m.name) - 1)
		JOIN type_edges e ON e.sub_id = t.id AND e.super_id IS NOT NULL AND e.how != 'embeds'
		JOIN symbols st ON st.id = e.super_id
		JOIN symbols sm ON sm.qualified = st.qualified || '.' || m.name
		WHERE m.id IN (%s) AND m.kind IN ('method', 'interface method')
			AND t.kind NOT IN ('func', 'method', 'interface method', 'constructor')
			AND sm.kind IN ('method', 'interface method')
			AND (m.arity = '' OR sm.arity = '' OR m.arity = sm.arity)
		ORDER BY m.id, sm.id`, func(rows *sql.Rows) error {
		var m, sm int64
		if err := rows.Scan(&m, &sm); err != nil {
			return err
		}
		out[m] = append(out[m], sm)
		return nil
	})
	return out, err
}

// ExternalCallers returns internal symbols that call an external reference,
// matched by prefix (for example an import path like "database/sql").
func (s *Store) ExternalCallers(refPrefix string, limit int) ([]Ref, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.db.Query(`SELECT fr.id, fr.qualified, fr.kind, ff.path || ':' || fr.start_line,
		e.line, ff.path, 1, e.to_ref
		FROM edges e JOIN symbols fr ON fr.id = e.from_id JOIN files ff ON ff.id = fr.file_id
		WHERE e.to_id IS NULL AND (e.to_ref = ? OR e.to_ref LIKE ? ESCAPE '\')
		ORDER BY e.to_ref, ff.path, e.line, e.id LIMIT ?`, refPrefix, escapeLike(refPrefix)+"%", limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Ref
	for rows.Next() {
		var r Ref
		var target string
		if err := rows.Scan(&r.ID, &r.Qualified, &r.Kind, &r.Location, &r.CallLine, &r.CallFile, &r.External, &target); err != nil {
			return nil, err
		}
		r.Confidence = "calls " + target
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) refs(q string, id int64) ([]Ref, error) {
	rows, err := s.db.Query(q, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Ref
	seen := map[string]bool{}
	for rows.Next() {
		var r Ref
		if err := rows.Scan(&r.ID, &r.Qualified, &r.Kind, &r.Location, &r.CallLine, &r.CallFile, &r.External, &r.Confidence); err != nil {
			return nil, err
		}
		// One entry per distinct target; the first call site is enough.
		if seen[r.Qualified] {
			continue
		}
		seen[r.Qualified] = true
		out = append(out, r)
	}
	return out, rows.Err()
}

// GraphNode is a node in a dependency tree.
type GraphNode struct {
	Ref
	Children []*GraphNode `json:"children,omitempty"`
	Repeated bool         `json:"repeated,omitempty"` // already expanded elsewhere
	// More counts the callers or callees left out: beyond maxChildren for
	// this node, or once the graph reached maxNodes.
	More int `json:"more,omitempty"`
}

// Graph expands callers or callees of a symbol breadth-first up to depth.
// Each symbol is expanded once; later occurrences are marked Repeated, which
// also keeps recursion and cycles finite. A node lists at most maxChildren
// callers or callees (internal ones first), and the graph stops growing at
// maxNodes; what is left out is counted in each node's More, so a function
// called from thousands of places cannot flood the answer.
func (s *Store) Graph(root Symbol, direction string, depth int, includeExternal bool, maxNodes, maxChildren int) (*GraphNode, int, error) {
	if depth <= 0 {
		depth = 2
	}
	if maxNodes <= 0 {
		maxNodes = 200
	}
	top := &GraphNode{Ref: Ref{ID: root.ID, Qualified: root.Qualified, Kind: root.Kind,
		Location: root.File + ":" + strconv.Itoa(root.StartLine)}}
	expanded := map[int64]bool{root.ID: true}
	level := []*GraphNode{top}
	count := 0
	for d := 0; d < depth && len(level) > 0; d++ {
		var next []*GraphNode
		for _, n := range level {
			if n.External {
				continue
			}
			var refs []Ref
			var err error
			if direction == "callers" {
				refs, err = s.Callers(n.ID)
			} else {
				refs, err = s.Callees(n.ID, includeExternal)
			}
			if err != nil {
				return nil, 0, err
			}
			for i, r := range refs {
				if count >= maxNodes || (maxChildren > 0 && i >= maxChildren) {
					n.More = len(refs) - i
					break
				}
				child := &GraphNode{Ref: r}
				if r.ID != 0 && expanded[r.ID] {
					child.Repeated = true
				} else if r.ID != 0 {
					expanded[r.ID] = true
					next = append(next, child)
				}
				n.Children = append(n.Children, child)
				count++
			}
		}
		level = next
	}
	return top, count, nil
}

// ftsWords splits free text into the words of a keyword search. Only letters,
// digits and underscores survive, so user input can never inject query syntax.
func ftsWords(text string) []string {
	return strings.FieldsFunc(text, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_'
	})
}

// SplitWords breaks identifiers into lower-case words so that a search for
// "payment" finds ProcessPayment, payment_service and HTTPPaymentClient.
func SplitWords(ident string) string {
	var words []string
	for _, part := range strings.FieldsFunc(ident, func(r rune) bool {
		return r == '.' || r == '_' || r == '-' || r == '/' || r == ' '
	}) {
		rs := []rune(part)
		start := 0
		for i := 1; i < len(rs); i++ {
			prev, cur := rs[i-1], rs[i]
			nextLower := i+1 < len(rs) && unicode.IsLower(rs[i+1])
			if (unicode.IsLower(prev) && unicode.IsUpper(cur)) ||
				(unicode.IsUpper(prev) && unicode.IsUpper(cur) && nextLower) ||
				(unicode.IsLetter(prev) != unicode.IsLetter(cur)) {
				words = append(words, strings.ToLower(string(rs[start:i])))
				start = i
			}
		}
		words = append(words, strings.ToLower(string(rs[start:])))
	}
	return strings.Join(words, " ")
}

func escapeLike(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}

// FileSummary describes one file: what it declares, imports, and how it is
// connected to the rest of the repository.
type FileSummary struct {
	Path      string     `json:"path"`
	Lang      string     `json:"lang"`
	Package   string     `json:"package"`
	Doc       string     `json:"doc,omitempty"`
	Imports   []string   `json:"imports"`
	Symbols   []FileDecl `json:"symbols"`
	DependsOn []FileLink `json:"depends_on"` // other files this file calls into
	UsedBy    []FileLink `json:"used_by"`    // other files that call into this file
}

// FileDecl is a declaration listed in a file summary.
type FileDecl struct {
	Qualified string `json:"qualified"`
	Kind      string `json:"kind"`
	Signature string `json:"signature"`
	Doc       string `json:"doc,omitempty"`
	Line      int    `json:"line"`
	Exported  bool   `json:"exported"`
}

// FileLink is a file related through calls, with the number of call sites.
type FileLink struct {
	Path  string `json:"path"`
	Calls int    `json:"calls"`
}

// FindFiles returns indexed paths equal to p, or ending in "/"+p.
func (s *Store) FindFiles(p string) ([]string, error) {
	p = strings.TrimPrefix(strings.TrimSpace(p), "./")
	rows, err := s.db.Query(`SELECT path FROM files WHERE test = 0 AND (path = ? OR path LIKE ? ESCAPE '\') ORDER BY path LIMIT 20`,
		p, "%/"+escapeLike(p))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			return nil, err
		}
		if path == p {
			return []string{p}, nil
		}
		out = append(out, path)
	}
	return out, rows.Err()
}

// FileSummary builds the summary of an indexed file by exact path.
func (s *Store) FileSummary(path string) (*FileSummary, error) {
	fs := &FileSummary{Path: path, Imports: []string{}, Symbols: []FileDecl{}, DependsOn: []FileLink{}, UsedBy: []FileLink{}}
	var id int64
	err := s.db.QueryRow(`SELECT id, lang, package, doc FROM files WHERE path = ?`, path).Scan(&id, &fs.Lang, &fs.Package, &fs.Doc)
	if err != nil {
		return nil, err
	}

	rows, err := s.db.Query(`SELECT path FROM imports WHERE file_id = ? ORDER BY path`, id)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			rows.Close()
			return nil, err
		}
		fs.Imports = append(fs.Imports, p)
	}
	rows.Close()

	rows, err = s.db.Query(`SELECT qualified, kind, signature, doc, start_line, exported
		FROM symbols WHERE file_id = ? ORDER BY start_line`, id)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var d FileDecl
		if err := rows.Scan(&d.Qualified, &d.Kind, &d.Signature, &d.Doc, &d.Line, &d.Exported); err != nil {
			rows.Close()
			return nil, err
		}
		if i := strings.IndexByte(d.Doc, '\n'); i >= 0 {
			d.Doc = d.Doc[:i]
		}
		fs.Symbols = append(fs.Symbols, d)
	}
	rows.Close()

	links := func(q string) ([]FileLink, error) {
		rows, err := s.db.Query(q, id, id)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		out := []FileLink{}
		for rows.Next() {
			var l FileLink
			if err := rows.Scan(&l.Path, &l.Calls); err != nil {
				return nil, err
			}
			out = append(out, l)
		}
		return out, rows.Err()
	}
	if fs.DependsOn, err = links(`SELECT tf.path, COUNT(*) FROM edges e
		JOIN symbols fr ON fr.id = e.from_id JOIN symbols t ON t.id = e.to_id JOIN files tf ON tf.id = t.file_id
		WHERE fr.file_id = ? AND t.file_id != ? GROUP BY tf.path ORDER BY COUNT(*) DESC, tf.path`); err != nil {
		return nil, err
	}
	if fs.UsedBy, err = links(`SELECT ff.path, COUNT(*) FROM edges e
		JOIN symbols t ON t.id = e.to_id JOIN symbols fr ON fr.id = e.from_id JOIN files ff ON ff.id = fr.file_id
		WHERE t.file_id = ? AND fr.file_id != ? GROUP BY ff.path ORDER BY COUNT(*) DESC, ff.path`); err != nil {
		return nil, err
	}
	return fs, nil
}
