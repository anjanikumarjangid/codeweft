package indexer

import (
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
		if v := jf.annotationValue(a, "value"); coll == "" && v != nil && jf.writtenOut(v) {
			coll = jf.template(v) // @Document("orders")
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
			tbl = jf.annotationArg(table, "value")
		}
		if v := jf.annotationValue(table, "value"); tbl == "" && v != nil && jf.writtenOut(v) {
			tbl = jf.template(v) // Spring Data JDBC: @Table("orders")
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
// An interface extending a generic interface of the repository with an
// entity (OrderRepository extends BaseRepository<Order>) is a repository
// if that interface is a repository base: one extending a Spring Data
// repository with a type variable for the entity, directly or through
// other bases. That is decided once everything is indexed.
func (jf *javaFile) repositoryEntity(n *sitter.Node, qual string) []store.Contract {
	var via []store.Contract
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
				args := namedChildren(kids[len(kids)-1])
				if len(args) == 0 {
					continue
				}
				ref := jf.typeRef(args[0])
				if _, isVar := jf.classVars[text(args[0], jf.src)]; isVar {
					ref = "" // a type variable: this is a base
				}
				switch {
				case springRepositories[base[strings.LastIndex(base, ".")+1:]] && ref != "":
					return []store.Contract{{Kind: store.ContractTable, Role: store.RoleUses, Name: store.EntityRef + ref,
						Symbol: qual, Line: line(n), Detail: store.RepositoryDetail, Exact: true}}
				case springRepositories[base[strings.LastIndex(base, ".")+1:]]:
					return []store.Contract{{Kind: store.ContractTable, Role: store.RoleUses, Name: store.RepositoryBase,
						Symbol: qual, Line: line(n), Detail: store.RepositoryBaseDetail, Exact: true}}
				case ref != "":
					via = append(via, store.Contract{Kind: store.ContractTable, Role: store.RoleUses, Name: store.EntityRef + ref,
						Symbol: qual, Line: line(n), Detail: store.RepositoryViaDetail, Exact: true, Target: jf.typeRef(kids[0])})
				default:
					via = append(via, store.Contract{Kind: store.ContractTable, Role: store.RoleUses, Name: store.RepositoryBase,
						Symbol: qual, Line: line(n), Detail: store.RepositoryViaDetail, Exact: true, Target: jf.typeRef(kids[0])})
				}
			}
		}
	}
	return via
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
	// (SELECT l.*): what is written out in full is known.
	exact := jf.writtenOut(v)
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
	if strings.Contains(query, "${java.const|") {
		// A constant of another class: its tables are read once it is known
		// (store.resolveContracts).
		return []store.Contract{{Kind: store.ContractTable, Role: store.RoleUses, Name: store.SQLQueryName(query, !native),
			Symbol: mq, Line: line(m), Detail: detail, Exact: exact}}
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

// SQLTable is a table a statement reads or writes (see store.SQLTables).
type SQLTable = store.SQLTable

// SQLTables lists the tables a SQL or JPQL statement reads or writes.
func SQLTables(stmt string, jpql bool) []SQLTable { return store.SQLTables(stmt, jpql) }

// writtenOut reports whether a string expression is known in full: string
// literals and text blocks, the file's constants, and concatenations of
// them.
func (jf *javaFile) writtenOut(n *sitter.Node) bool {
	switch n.Type() {
	case "string_literal", "text_block":
		return true
	case "parenthesized_expression":
		kids := namedChildren(n)
		return len(kids) == 1 && jf.writtenOut(kids[0])
	case "binary_expression":
		l, r := field(n, "left"), field(n, "right")
		return l != nil && r != nil && jf.writtenOut(l) && jf.writtenOut(r)
	case "identifier":
		v, ok := jf.consts[text(n, jf.src)]
		return ok && !strings.Contains(v, "${") // a property placeholder or another class's constant
	}
	return false
}
