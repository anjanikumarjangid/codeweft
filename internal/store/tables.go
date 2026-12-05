package store

import (
	"database/sql"
	"strings"
	"unicode"
)

// ContractTable is a database table, or a MongoDB collection: the class
// mapped to it provides it; a Spring Data repository of that class, a
// query naming it, and the code calling the repository use it. Method is
// AccessRead or AccessWrite when known.
const ContractTable = "table"

// Table access, in a table contract's Method.
const (
	AccessRead  = "read"
	AccessWrite = "write"
)

// Markers in a table use's Name, resolved once every type is indexed.
const (
	// EntityRef + a type reference: the table of that entity class (a
	// Spring Data repository's first type argument).
	EntityRef = "entity:"
	// EntityName + a JPA entity name: the table of the entity with that
	// name (JPQL names entities, not tables).
	EntityName = "jpql:"
)

// RepositoryDetail is the Detail of a Spring Data repository's use of its
// entity's table.
const RepositoryDetail = "Spring Data repository"

// Rows the parser writes for repositories extending a base of their own,
// settled in resolveTables and never shown: RepositoryBase names a
// repository base (interface Base<T> extends JpaRepository<T, Long>);
// RepositoryViaDetail marks an interface extending another generic
// interface (Target), which is a repository of its entity (Name) if Target
// is a base, or itself a base if Name is RepositoryBase.
const (
	RepositoryBase       = "repository-base"
	RepositoryBaseDetail = "Spring Data repository base"
	RepositoryViaDetail  = "Spring Data repository through a base"
)

// repositoryBases settles the rows of repositories extending a base of
// their own: a repository through a base becomes a repository, and every
// row about bases is dropped.
func (s *Store) repositoryBases(in []ContractRow) []ContractRow {
	bases := map[string]bool{}
	var via []int
	for i, c := range in {
		switch {
		case c.Kind == ContractTable && c.Detail == RepositoryBaseDetail:
			bases[c.Symbol] = true
		case c.Kind == ContractTable && c.Detail == RepositoryViaDetail:
			via = append(via, i)
		}
	}
	if len(via) == 0 && len(bases) == 0 {
		return in
	}
	targets := map[int]string{}
	for _, i := range via {
		if t, ok := s.typeByRef(in[i].Target); ok {
			targets[i] = t
		}
	}
	// Bases of bases: until nothing changes.
	for changed := true; changed; {
		changed = false
		for _, i := range via {
			if in[i].Name == RepositoryBase && bases[targets[i]] && !bases[in[i].Symbol] {
				bases[in[i].Symbol], changed = true, true
			}
		}
	}
	out := in[:0:0]
	for i, c := range in {
		if c.Kind != ContractTable || (c.Detail != RepositoryBaseDetail && c.Detail != RepositoryViaDetail) {
			out = append(out, c)
			continue
		}
		if c.Detail == RepositoryViaDetail && c.Name != RepositoryBase && bases[targets[i]] {
			c.Detail, c.Target = RepositoryDetail, ""
			out = append(out, c)
		}
	}
	return out
}

// PhysicalName is the table name Spring Boot gives a JPA name by default
// (CamelCaseToUnderscoresNamingStrategy): an underscore before each upper-
// case letter that follows a lower-case letter or digit, all lower-cased.
// OrderLine -> order_line.
func PhysicalName(s string) string {
	var b strings.Builder
	rs := []rune(s)
	for i, r := range rs {
		if i > 0 && unicode.IsUpper(r) && (unicode.IsLower(rs[i-1]) || unicode.IsDigit(rs[i-1])) {
			b.WriteByte('_')
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return b.String()
}

var (
	writeWords = []string{"save", "delete", "remove", "insert", "update", "persist", "merge", "flush", "upsert"}
	readWords  = []string{"find", "get", "read", "query", "search", "stream", "count", "exists", "list", "load", "fetch",
		"select", "lookup"}
)

// accessByName guesses whether a repository method reads or writes from its
// name, following Spring Data's conventions (findBy..., save, deleteBy...):
// by its first word, else by the first word of its name that tells
// (criteriaSearch reads, bulkUpdate writes).
func accessByName(m string) string {
	for _, p := range writeWords {
		if strings.HasPrefix(m, p) {
			return AccessWrite
		}
	}
	for _, p := range readWords {
		if strings.HasPrefix(m, p) {
			return AccessRead
		}
	}
	for _, w := range camelWords(m)[1:] {
		w = strings.ToLower(w)
		for _, p := range writeWords {
			if w == p {
				return AccessWrite
			}
		}
		for _, p := range readWords {
			if w == p {
				return AccessRead
			}
		}
	}
	return ""
}

// camelWords splits a camelCase name into its words.
func camelWords(s string) []string {
	var out []string
	start := 0
	for i, r := range s {
		if i > 0 && unicode.IsUpper(r) {
			out = append(out, s[start:i])
			start = i
		}
	}
	return append(out, s[start:])
}

// resolveTables names the tables of table uses (an entity class, a JPQL
// entity name) after the classes mapped to them, and adds, for each Spring
// Data repository, the code calling it: methods declared on the
// repository, and methods it inherits from Spring Data (save, findAll)
// called on a field of the repository's type.
func (s *Store) resolveTables(in []ContractRow) ([]ContractRow, error) {
	byClass := map[string]string{}  // entity class -> table
	byEntity := map[string]string{} // JPA entity name -> table
	any := false
	for _, c := range in {
		if c.Kind != ContractTable {
			continue
		}
		any = true
		if c.Role == RoleProvides {
			byClass[c.Symbol] = c.Name
			if name, ok := strings.CutPrefix(c.Detail, "JPA entity "); ok {
				byEntity[name] = c.Name
			}
		}
	}
	if !any {
		return in, nil
	}
	in = s.repositoryBases(in)
	out := make([]ContractRow, 0, len(in))
	queries := map[string][]ContractRow{} // @Query uses by method
	var repos []ContractRow
	for _, c := range in {
		if c.Kind == ContractTable && c.Role == RoleUses {
			switch {
			case strings.HasPrefix(c.Name, EntityRef):
				ref := strings.TrimPrefix(c.Name, EntityRef)
				class, ok := s.typeByRef(ref)
				if t, mapped := byClass[class]; ok && mapped {
					c.Name, c.Target = t, class
				} else {
					// The entity is not indexed (another module): Spring's
					// default name for its class, as a guess.
					short := ref[strings.LastIndexAny(ref, ".@~?^|")+1:]
					c.Name, c.Exact = PhysicalName(short), false
				}
			case strings.HasPrefix(c.Name, EntityName):
				name := strings.TrimPrefix(c.Name, EntityName)
				if t, ok := byEntity[name]; ok {
					c.Name = t
				} else {
					c.Name, c.Exact = PhysicalName(name), false
				}
			}
			if c.Detail == RepositoryDetail {
				repos = append(repos, c)
			} else {
				queries[c.Symbol] = append(queries[c.Symbol], c)
			}
		}
		out = append(out, c)
	}
	for _, repo := range repos {
		calls, err := s.repositoryCalls(repo.Symbol)
		if err != nil {
			return nil, err
		}
		seen := map[string]bool{}
		for _, call := range calls {
			// A method with an @Query uses the tables of its query.
			uses := queries[repo.Symbol+"."+call.method]
			if len(uses) == 0 {
				u := repo
				u.Method = accessByName(call.method)
				uses = []ContractRow{u}
			}
			for _, u := range uses {
				key := call.caller + "|" + u.Name + "|" + u.Method
				if seen[key] {
					continue
				}
				seen[key] = true
				d := u
				d.Symbol, d.File, d.Line = call.caller, call.file, call.line
				d.Detail = "through " + repo.Symbol[strings.LastIndexByte(repo.Symbol, '.')+1:] + "." + call.method
				out = append(out, d)
			}
		}
	}
	return out, nil
}

// repoCall is a call of a repository's method.
type repoCall struct {
	caller, method, file string
	line                 int
}

// repositoryCalls lists the calls of a repository's methods: those declared
// on it (resolved call edges), and those it inherits from outside the
// repository (save, findAll), called on a field declared with its type.
func (s *Store) repositoryCalls(repo string) ([]repoCall, error) {
	var out []repoCall
	rows, err := s.db.Query(`SELECT fr.qualified, t.name, ff.path, e.line FROM edges e
		JOIN symbols t ON t.id = e.to_id JOIN symbols fr ON fr.id = e.from_id JOIN files ff ON ff.id = fr.file_id
		WHERE t.qualified LIKE ? ESCAPE '\' AND t.qualified = ? || '.' || t.name
		ORDER BY ff.path, e.line, e.id`, escapeLike(repo)+".%", repo)
	if err != nil {
		return nil, err
	}
	if out, err = scanRepoCalls(rows, out); err != nil {
		return nil, err
	}
	// Calls on a field of the repository's type whose method is not
	// declared on it: inherited from Spring Data.
	short := repo[strings.LastIndexByte(repo, '.')+1:]
	rows, err = s.db.Query(`SELECT r.caller, r.c, f.path, r.line, fl.type_ref FROM raw_calls r
		JOIN fields fl ON fl.owner = r.a AND fl.name = r.b JOIN files f ON f.id = r.file_id
		WHERE r.form = 'field' AND (fl.type_ref = ? OR fl.type_ref LIKE ? ESCAPE '\')
		ORDER BY f.path, r.line, r.id`, repo, "%"+escapeLike(short))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type cand struct {
		repoCall
		ref string
	}
	var cands []cand
	for rows.Next() {
		var c cand
		if err := rows.Scan(&c.caller, &c.method, &c.file, &c.line, &c.ref); err != nil {
			return nil, err
		}
		cands = append(cands, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	resolved := map[string]bool{}
	for _, c := range cands {
		ok, seen := resolved[c.ref]
		if !seen {
			t, found := s.typeByRef(c.ref)
			ok = found && t == repo
			resolved[c.ref] = ok
		}
		if !ok {
			continue
		}
		var declared int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM symbols WHERE qualified = ?`, repo+"."+c.method).Scan(&declared); err != nil {
			return nil, err
		}
		if declared == 0 { // declared ones came with the call edges above
			out = append(out, c.repoCall)
		}
	}
	return out, nil
}

func scanRepoCalls(rows *sql.Rows, out []repoCall) ([]repoCall, error) {
	defer rows.Close()
	for rows.Next() {
		var c repoCall
		if err := rows.Scan(&c.caller, &c.method, &c.file, &c.line); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
