package indexer

import (
	"regexp"
	"strings"

	sitter "github.com/smacker/go-tree-sitter"

	"github.com/anjanikumarjangid/codeweft/internal/store"
)

// Database tables, Java. A mapped class provides its table; what reads or
// writes it uses it.
//
//	JPA                 @Entity [@Table(name = "orders")] class: the table, by
//	                    default the entity name in Spring Boot's naming
//	                    (OrderLine -> order_line)
//	Spring Data JDBC    @Table("orders") class
//	MongoDB             @Document(collection = "orders") class: the collection,
//	                    by default the class name with a lower-case first letter
//	Spring Data         interface OrderRepository extends JpaRepository<Order, Long>:
//	                    uses the entity's table; the code calling it is found
//	                    once everything is indexed (store.resolveContracts)
//	@Query              JPQL (entity names) or native SQL (table names), each
//	                    table read or written

// springRepositories are the Spring Data repository interfaces whose first
// type argument is the entity they store.
var springRepositories = map[string]bool{
	"Repository": true, "CrudRepository": true, "ListCrudRepository": true,
	"PagingAndSortingRepository": true, "ListPagingAndSortingRepository": true,
	"JpaRepository": true, "JpaSpecificationExecutor": true, "QuerydslPredicateExecutor": true,
	"MongoRepository": true, "ReactiveCrudRepository": true, "ReactiveMongoRepository": true,
	"ReactiveSortingRepository": true, "R2dbcRepository": true, "CassandraRepository": true,
	"ElasticsearchRepository": true,
}

// entityTable returns the table or collection a class is mapped to.
func (jf *javaFile) entityTable(n *sitter.Node, name, qual string) []store.Contract {
	mods := modifiersOf(n)
	if a, ok := jf.annotation(mods, "Document"); ok {
		coll := jf.annotationArg(a, "collection")
		if coll == "" {
			coll = jf.annotationArg(a, "value")
		}
		if coll == "" && jf.annotationValue(a, "value") == nil {
			coll = strings.ToLower(name[:1]) + name[1:]
		}
		if coll == "" || strings.Contains(coll, "#{") {
			return nil // SpEL: computed at run time
		}
		return []store.Contract{{Kind: store.ContractTable, Role: store.RoleProvides, Name: coll, Symbol: qual,
			Line: line(n), Detail: "MongoDB collection", Exact: true}}
	}
	entity, isEntity := jf.annotation(mods, "Entity")
	table, hasTable := jf.annotation(mods, "Table")
	if !isEntity && !hasTable {
		return nil
	}
	entityName := name
	if isEntity {
		if v := jf.annotationArg(entity, "name"); v != "" {
			entityName = v
		}
	}
	tbl := ""
	if hasTable {
		tbl = jf.annotationArg(table, "name")
		if tbl == "" {
			tbl = jf.annotationArg(table, "value") // Spring Data JDBC: @Table("orders")
		}
	}
	if tbl == "" {
		tbl = entityName
	}
	detail := "JPA entity " + entityName
	if !isEntity {
		detail = "Spring Data table"
	}
	return []store.Contract{{Kind: store.ContractTable, Role: store.RoleProvides, Name: store.PhysicalName(tbl),
		Symbol: qual, Line: line(n), Detail: detail, Exact: true}}
}

// repositoryEntity returns, for a Spring Data repository interface, the use
// of its entity's table: resolved to the table once the entity is indexed.
func (jf *javaFile) repositoryEntity(n *sitter.Node, qual string) []store.Contract {
	for _, c := range namedChildren(n) {
		if c.Type() != "extends_interfaces" {
			continue
		}
		for _, list := range namedChildren(c) {
			for _, t := range namedChildren(list) {
				if t.Type() != "generic_type" {
					continue
				}
				kids := namedChildren(t)
				if len(kids) < 2 {
					continue
				}
				base := text(kids[0], jf.src)
				if !springRepositories[base[strings.LastIndex(base, ".")+1:]] {
					continue
				}
				args := namedChildren(kids[len(kids)-1])
				if len(args) == 0 {
					continue
				}
				if ref := jf.typeRef(args[0]); ref != "" {
					return []store.Contract{{Kind: store.ContractTable, Role: store.RoleUses, Name: store.EntityRef + ref,
						Symbol: qual, Line: line(n), Detail: store.RepositoryDetail, Exact: true}}
				}
			}
		}
	}
	return nil
}

// queryTables returns the tables an @Query method reads or writes: by
// entity name in JPQL, by table name in native SQL.
func (jf *javaFile) queryTables(m *sitter.Node, mq string) []store.Contract {
	a, ok := jf.annotation(modifiersOf(m), "Query")
	if !ok {
		return nil
	}
	v := jf.annotationValue(a, "value")
	if v == nil {
		return nil
	}
	query := jf.template(v)
	// "*" marks what template could not evaluate, but SQL has its own
	// (SELECT l.*): a plain literal is known in full.
	exact := v.Type() == "string_literal" || !strings.Contains(query, "*")
	native := jf.annotationArg(a, "nativeQuery") == "true"
	if !native {
		if nv := jf.annotationValue(a, "nativeQuery"); nv != nil && text(nv, jf.src) == "true" {
			native = true
		}
	}
	detail := "@Query"
	if native {
		detail = "native @Query"
	}
	var out []store.Contract
	for _, t := range SQLTables(query, !native) {
		name := t.Name
		if !native {
			name = store.EntityName + name
		}
		out = append(out, store.Contract{Kind: store.ContractTable, Role: store.RoleUses, Name: name,
			Method: t.Access, Symbol: mq, Line: line(m), Detail: detail, Exact: exact})
	}
	return out
}

// SQLTable is a table a statement reads or writes.
type SQLTable struct {
	Name   string
	Access string // store.AccessRead or store.AccessWrite
}

var (
	sqlTableRef = regexp.MustCompile(`(?i)\b(FROM|JOIN|UPDATE|INTO)\s+([A-Za-z_"` + "`" + `\[][\w$."` + "`" + `\]]*)`)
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
		access := store.AccessRead
		if write && (kw == "UPDATE" || kw == "INTO" || (kw == "FROM" && len(out) == 0 && strings.HasPrefix(strings.ToUpper(strings.TrimSpace(stmt)), "DELETE"))) {
			access = store.AccessWrite
		}
		if i, ok := seen[name]; ok {
			if access == store.AccessWrite {
				out[i].Access = access
			}
			continue
		}
		seen[name] = len(out)
		out = append(out, SQLTable{Name: name, Access: access})
	}
	return out
}
