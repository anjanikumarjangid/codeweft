package store

import (
	"regexp"
	"strings"
)

// SQLQuery marks a table use whose query names a constant of another
// class: SQLQuery + "jpql|" or "sql|" + the query with its constant
// references, read for tables once they are resolved.
const SQLQuery = "query:"

// SQLQueryName is the Name of a table use whose query is read later.
func SQLQueryName(query string, jpql bool) string {
	if jpql {
		return SQLQuery + "jpql|" + query
	}
	return SQLQuery + "sql|" + query
}

// queryTables replaces each table use of a query read late (SQLQuery) by
// a use of each table the query names.
func queryTables(in []ContractRow) []ContractRow {
	out := make([]ContractRow, 0, len(in))
	for _, c := range in {
		rest, ok := strings.CutPrefix(c.Name, SQLQuery)
		if c.Kind != ContractTable || !ok {
			out = append(out, c)
			continue
		}
		lang, query, _ := strings.Cut(rest, "|")
		for _, t := range SQLTables(query, lang == "jpql") {
			u := c
			u.Name, u.Method = t.Name, t.Access
			if lang == "jpql" {
				u.Name = EntityName + t.Name
			}
			out = append(out, u)
		}
	}
	return out
}

// SQLTable is a table a statement reads or writes.
type SQLTable struct {
	Name   string
	Access string // AccessRead or AccessWrite
}

var (
	// The keyword must not follow ':' or '@': BETWEEN :from AND :to names
	// parameters, not a table.
	sqlTableRef = regexp.MustCompile(`(?i)(?:^|[^:@\w])(FROM|JOIN|UPDATE|INTO)\s+([A-Za-z_"` + "`" + `\[][\w$."` + "`" + `\]]*)`)
	sqlWrite    = regexp.MustCompile(`(?i)^\s*(INSERT|UPDATE|DELETE|MERGE|REPLACE|UPSERT)\b`)
	sqlKeywords = map[string]bool{"select": true, "fetch": true, "lateral": true, "unnest": true, "only": true,
		"left": true, "right": true, "inner": true, "outer": true, "cross": true, "full": true, "natural": true,
		"dual": true, "values": true, "set": true, "where": true}
)

// SQLTables lists the tables a SQL or JPQL statement names after FROM, JOIN,
// UPDATE and INTO, in order, once each. The table an INSERT, UPDATE or
// DELETE changes is written; the others are read. In JPQL (entity names),
// a join along an association (JOIN o.items) names no entity and is
// skipped; in SQL, a schema prefix is dropped and names are lower-cased.
func SQLTables(stmt string, jpql bool) []SQLTable {
	write := sqlWrite.MatchString(stmt)
	var out []SQLTable
	seen := map[string]int{}
	for _, m := range sqlTableRef.FindAllStringSubmatch(stmt, -1) {
		kw, name := strings.ToUpper(m[1]), strings.Trim(m[2], "\"`[]")
		if name == "" || sqlKeywords[strings.ToLower(name)] || strings.HasPrefix(name, ":") || strings.HasPrefix(name, "?") {
			continue
		}
		if jpql {
			if strings.Contains(name, ".") {
				continue // a path along an association
			}
		} else {
			name = strings.Trim(name[strings.LastIndex(name, ".")+1:], "\"`[]")
			name = strings.ToLower(name)
		}
		access := AccessRead
		if write && (kw == "UPDATE" || kw == "INTO" || (kw == "FROM" && len(out) == 0 && strings.HasPrefix(strings.ToUpper(strings.TrimSpace(stmt)), "DELETE"))) {
			access = AccessWrite
		}
		if i, ok := seen[name]; ok {
			if access == AccessWrite {
				out[i].Access = access
			}
			continue
		}
		seen[name] = len(out)
		out = append(out, SQLTable{Name: name, Access: access})
	}
	return out
}
