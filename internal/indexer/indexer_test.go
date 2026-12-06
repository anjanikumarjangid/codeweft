package indexer_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"

	"github.com/anjanikumarjangid/codeweft/internal/indexer"
	"github.com/anjanikumarjangid/codeweft/internal/links"
	"github.com/anjanikumarjangid/codeweft/internal/store"
)

var update = flag.Bool("update", false, "rewrite golden files")

func indexSample(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	res, err := indexer.Index("../../testdata/sample", st, indexer.Options{})
	if err != nil {
		t.Fatal(err)
	}
	// 12 Go (one of them generated), 21 Java, 8 Python, 6 TypeScript, 2
	// proto and 6 configuration files; test files are kept apart and not
	// counted.
	if res.Files != 64 || res.Generated != 1 || res.Skipped != 0 {
		t.Fatalf("got %d files (%d generated), %d skipped; want 64 (1), 0", res.Files, res.Generated, res.Skipped)
	}
	return st
}

// TestIndexGolden compares every extracted symbol, without bodies, against a
// checked-in expectation. Run `go test ./... -update` after intended changes.
func TestIndexGolden(t *testing.T) {
	st := indexSample(t)
	syms, err := st.All()
	if err != nil {
		t.Fatal(err)
	}
	for i := range syms {
		syms[i].Body = ""
	}
	got, err := json.MarshalIndent(syms, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	golden := "../../testdata/sample.golden.json"
	if *update {
		if err := os.WriteFile(golden, append(got, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("%v (run with -update to create it)", err)
	}
	if string(append(got, '\n')) != string(want) {
		t.Errorf("index differs from %s; run `go test ./internal/indexer -update` and review the diff.\ngot:\n%s", golden, got)
	}
}

func TestReindexReplacesData(t *testing.T) {
	st := indexSample(t)
	if _, err := indexer.Index("../../testdata/sample", st, indexer.Options{}); err != nil {
		t.Fatal(err)
	}
	files, syms, _, err := st.Stats()
	if err != nil {
		t.Fatal(err)
	}
	if files != 64 || syms != 314 {
		t.Fatalf("after re-index: %d files, %d symbols; want 64 and 314", files, syms)
	}
	hits, err := st.Search("payment", store.SearchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]int{}
	for _, h := range hits {
		seen[h.Qualified]++
	}
	for q, n := range seen {
		if n > 1 {
			t.Errorf("%s returned %d times after re-index", q, n)
		}
	}
}

func TestSearch(t *testing.T) {
	st := indexSample(t)
	cases := []struct {
		query, kind, wantFirst string
	}{
		// camelCase words are searchable on their own
		{"payment", "", "payments.PaymentService"},
		{"process payment", "", "payments.PaymentService.ProcessPayment"},
		// prefix matching
		{"refun", "interface method", "payments.Gateway.Refund"},
		// doc comments are searchable
		{"rate limiter", "", "ratelimit.TokenBucket"},
		// kind filter
		{"payment", "method", "payments.PaymentService.ProcessPayment"},
		// FTS5 syntax in user input must not break the query
		{`"payment*)(`, "", "payments.PaymentService"},
	}
	for _, c := range cases {
		hits, err := st.Search(c.query, store.SearchOptions{Kind: c.kind})
		if err != nil {
			t.Errorf("Search(%q): %v", c.query, err)
			continue
		}
		if len(hits) == 0 {
			t.Errorf("Search(%q): no results", c.query)
			continue
		}
		if hits[0].Qualified != c.wantFirst {
			t.Errorf("Search(%q, kind=%q) first = %s, want %s", c.query, c.kind, hits[0].Qualified, c.wantFirst)
		}
	}
	// Operator-looking words are treated as plain terms, never as syntax.
	if _, err := st.Search(`NEAR(payment OR "x" AND*`, store.SearchOptions{}); err != nil {
		t.Errorf("operator-looking query failed: %v", err)
	}
	if hits, _ := st.Search("   ", store.SearchOptions{}); len(hits) != 0 {
		t.Errorf("blank query returned %d hits", len(hits))
	}
}

func TestLookup(t *testing.T) {
	st := indexSample(t)
	for name, want := range map[string]string{
		"payments.PaymentService.ProcessPayment": "payments.PaymentService.ProcessPayment",
		"ProcessPayment":                         "payments.PaymentService.ProcessPayment",
		"TokenBucket.Allow":                      "ratelimit.TokenBucket.Allow",
	} {
		syms, err := st.Lookup(name)
		if err != nil || len(syms) != 1 || syms[0].Qualified != want {
			t.Errorf("Lookup(%q) = %v, %v; want %s", name, syms, err, want)
			continue
		}
		if syms[0].Body == "" || syms[0].StartLine == 0 {
			t.Errorf("Lookup(%q) missing body or position", name)
		}
	}
	if syms, _ := st.Lookup("DoesNotExist"); len(syms) != 0 {
		t.Errorf("unknown name matched %d symbols", len(syms))
	}
}

// TestCallGraphGolden checks every resolved and external edge in the sample
// repo against a hand-reviewed expectation.
func TestCallGraphGolden(t *testing.T) {
	st := indexSample(t)
	syms, err := st.All()
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, s := range syms {
		callees, err := st.Callees(s.ID, true)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range callees {
			lines = append(lines, fmt.Sprintf("%s -> %s [%s] line %d", s.Qualified, c.Qualified, c.Confidence, c.CallLine))
		}
	}
	got := strings.Join(lines, "\n") + "\n"
	golden := "../../testdata/sample.callgraph.golden"
	if *update {
		if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("%v (run with -update to create it)", err)
	}
	if got != string(want) {
		t.Errorf("call graph differs from %s:\n%s", golden, got)
	}
}

// TestTypeHierarchyGolden compares every direct supertype relation in the
// fixture against a checked-in expectation.
func TestTypeHierarchyGolden(t *testing.T) {
	st := indexSample(t)
	syms, err := st.All()
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, s := range syms {
		sups, err := st.Supertypes(s.ID, 1)
		if err != nil {
			t.Fatal(err)
		}
		for _, u := range sups {
			ext := ""
			if u.External {
				ext = " (external)"
			}
			lines = append(lines, fmt.Sprintf("%s -> %s [%s]%s", s.Qualified, u.Qualified, u.How, ext))
		}
	}
	got := strings.Join(lines, "\n") + "\n"
	golden := "../../testdata/sample.types.golden"
	if *update {
		if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("%v (run with -update to create it)", err)
	}
	if got != string(want) {
		t.Errorf("type hierarchy differs from %s:\n%s", golden, got)
	}
}

// TestImplementations spells out the cases the type hierarchy must get
// right, independently of the golden file.
func TestImplementations(t *testing.T) {
	st := indexSample(t)
	one := func(name string) store.Symbol {
		t.Helper()
		syms, err := st.Lookup(name)
		if err != nil || len(syms) != 1 {
			t.Fatalf("lookup %s: %v %v", name, syms, err)
		}
		return syms[0]
	}
	names := func(links []store.TypeLink, err error) string {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, l := range links {
			out = append(out, fmt.Sprintf("%s[%s,%d]", l.Qualified, l.How, l.Depth))
		}
		return strings.Join(out, " ")
	}
	for _, c := range []struct{ name, got, want string }{
		// Go: by method set. LoggingGateway gets its methods from the embedded
		// *StripeGateway; FakeGateway.Refund() has the wrong parameters; the
		// interface that embeds Gateway extends it.
		{"Gateway implementations", names(st.Subtypes(one("payments.Gateway").ID, 5)),
			"checkout.wrappedGateway[method set,1] payments.AuditedGateway[extends,1] payments.DoubleGateway[method set,1] payments.LoggingGateway[method set,1] payments.StripeGateway[method set,1] payments.VoidingGateway[extends,1]"},
		// DoubleGateway's Void is ambiguous (two embeddings at depth 1).
		{"VoidingGateway implementations", names(st.Subtypes(one("payments.VoidingGateway").ID, 5)),
			"checkout.wrappedGateway[method set,1] payments.AuditedGateway[extends,1] payments.LoggingGateway[method set,1] payments.StripeGateway[method set,1]"},
		// Overlapping embedded interfaces: the method set is their union.
		{"AuditedGateway implementations", names(st.Subtypes(one("payments.AuditedGateway").ID, 5)),
			"checkout.wrappedGateway[method set,1] payments.LoggingGateway[method set,1] payments.StripeGateway[method set,1]"},
		{"embedding is not subtyping", names(st.Subtypes(one("payments.StripeGateway").ID, 5)), ""},
		{"LoggingGateway supertypes", names(st.Supertypes(one("payments.LoggingGateway").ID, 1)),
			"payments.AuditedGateway[method set,1] payments.Gateway[method set,1] payments.StripeGateway[embeds,1] payments.VoidingGateway[method set,1] payments.settler[method set,1]"},
		// An unexported method is only the interface's own when declared in
		// its package: checkout.localSettler's settle is not, while
		// checkout.wrappedGateway gets payments' settle by embedding.
		{"settler implementations", names(st.Subtypes(one("payments.settler").ID, 5)),
			"checkout.wrappedGateway[method set,1] payments.DoubleGateway[method set,1] payments.LoggingGateway[method set,1] payments.StripeGateway[method set,1]"},
		// The predeclared error interface contributes Error() string.
		{"CodedError implementations", names(st.Subtypes(one("payments.CodedError").ID, 5)),
			"payments.DeclineError[method set,1]"},
		// Java: declared, followed through the class hierarchy.
		{"OrderRepository implementations", names(st.Subtypes(one("com.shop.orders.OrderRepository").ID, 5)),
			"com.shop.orders.InMemoryOrderRepository[implements,1] com.shop.orders.CountingOrderRepository[extends,2]"},
		{"CountingOrderRepository supertypes", names(st.Supertypes(one("com.shop.orders.CountingOrderRepository").ID, 5)),
			"com.shop.orders.InMemoryOrderRepository[extends,1] com.shop.orders.OrderRepository[implements,2] java.io.Serializable[implements,1]"},
		{"implementers of an external interface", names(st.ExternalSubtypes("Serializable")),
			"com.shop.orders.CountingOrderRepository[implements,1]"},
		// Python: base classes.
		{"ItemRepository subclasses", names(st.Subtypes(one("py.inventory.models.ItemRepository").ID, 5)),
			"py.inventory.models.CachedItemRepository[extends,1]"},
		// Methods: implementations and overrides, and the reverse.
		{"Gateway.Charge implementations", names(st.MethodImplementations(one("payments.Gateway.Charge"), 5)),
			"payments.StripeGateway.Charge[implements,1]"},
		{"OrderRepository.save implementations", names(st.MethodImplementations(one("com.shop.orders.OrderRepository.save"), 5)),
			"com.shop.orders.InMemoryOrderRepository.save[implements,1] com.shop.orders.CountingOrderRepository.save[implements,2]"},
		{"ItemRepository.get overrides", names(st.MethodImplementations(one("py.inventory.models.ItemRepository.get"), 5)),
			"py.inventory.models.CachedItemRepository.get[overrides,1]"},
		{"CountingOrderRepository.save supers", names(st.MethodSupers(one("com.shop.orders.CountingOrderRepository.save"), 5)),
			"com.shop.orders.InMemoryOrderRepository.save[overrides,1] com.shop.orders.OrderRepository.save[implements,2]"},
	} {
		if c.got != c.want {
			t.Errorf("%s:\n got: %s\nwant: %s", c.name, c.got, c.want)
		}
	}
}

func TestCallersAndGraph(t *testing.T) {
	st := indexSample(t)
	target, err := st.Lookup("payments.PaymentService.ProcessPayment")
	if err != nil || len(target) != 1 {
		t.Fatalf("lookup: %v %v", target, err)
	}
	callers, err := st.Callers(target[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	// Checkout's call is exact (svc's type comes from NewPaymentService's
	// result); audit's goes through a function value, matched by name.
	if len(callers) != 2 || callers[0].Qualified != "checkout.Checkout" || callers[0].Confidence != "exact" ||
		callers[1].Qualified != "checkout.audit" || callers[1].Confidence != "name" {
		t.Fatalf("callers of ProcessPayment = %+v, want checkout.Checkout (exact) and checkout.audit (name)", callers)
	}

	// Checkout -> ProcessPayment -> Gateway.Charge, two levels deep.
	root, err := st.Lookup("checkout.Checkout")
	if err != nil || len(root) != 1 {
		t.Fatal(err)
	}
	g, n, err := st.Graph(root[0], "callees", 2, false, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if n == 0 {
		t.Fatal("empty graph")
	}
	found := false
	for _, c := range g.Children {
		if c.Qualified == "payments.PaymentService.ProcessPayment" {
			for _, cc := range c.Children {
				if cc.Qualified == "payments.Gateway.Charge" {
					found = true
				}
			}
		}
	}
	if !found {
		t.Errorf("depth-2 graph missing Checkout -> ProcessPayment -> Gateway.Charge")
	}

	ext, err := st.ExternalCallers("sync", 10)
	if err != nil || len(ext) == 0 || ext[0].Qualified != "ratelimit.TokenBucket.Allow" {
		t.Errorf("ExternalCallers(sync) = %+v, %v", ext, err)
	}
}

// TestInterfaceBridging checks that calls through an interface or a
// superclass method count as calls of the methods implementing or
// overriding it, as with a Spring service injected by its interface.
func TestInterfaceBridging(t *testing.T) {
	st := indexSample(t)
	callers := func(name string) string {
		t.Helper()
		syms, err := st.Lookup(name)
		if err != nil || len(syms) != 1 {
			t.Fatalf("lookup %s: %v %v", name, syms, err)
		}
		refs, err := st.Callers(syms[0].ID)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, r := range refs {
			s := r.Qualified
			if r.Via != "" {
				s += " via " + r.Via
			}
			out = append(out, s)
		}
		return strings.Join(out, ", ")
	}
	for _, c := range []struct{ name, want string }{
		// Java: OrderService.place calls repo.save on the interface.
		{"com.shop.orders.InMemoryOrderRepository.save",
			"com.shop.orders.CountingOrderRepository.save, com.shop.orders.OrderService.place via com.shop.orders.OrderRepository.save"},
		// Two levels up: Counting overrides InMemory, which implements the
		// interface. Its own super.save() call is not a call of itself.
		{"com.shop.orders.CountingOrderRepository.save",
			"com.shop.orders.OrderService.place via com.shop.orders.OrderRepository.save"},
		// Go: method sets. PaymentService calls the Gateway interface.
		{"payments.StripeGateway.Charge", "payments.PaymentService.ProcessPayment via payments.Gateway.Charge"},
		// The interface method itself is unchanged.
		{"com.shop.orders.OrderRepository.save", "com.shop.orders.OrderService.place"},
	} {
		if got := callers(c.name); got != c.want {
			t.Errorf("callers of %s:\n got: %s\nwant: %s", c.name, got, c.want)
		}
	}
	// The dependency graph follows the same calls.
	syms, _ := st.Lookup("com.shop.orders.InMemoryOrderRepository.findById")
	g, _, err := st.Graph(syms[0], "callers", 2, false, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(g.Children) != 0 {
		t.Errorf("findById has no callers, got %+v", g.Children)
	}
}

// copyTree copies the fixture repo so a test can modify it.
func copyTree(t *testing.T, src string) string {
	t.Helper()
	dst := t.TempDir()
	err := filepath.WalkDir(src, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
	return dst
}

func TestReindexIncremental(t *testing.T) {
	repo := copyTree(t, "../../testdata/sample")
	st, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := indexer.Index(repo, st, indexer.Options{}); err != nil {
		t.Fatal(err)
	}

	// No changes: nothing is re-parsed and the graph is identical.
	res, err := indexer.Reindex(repo, st, indexer.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Files != 0 || res.Unchanged != 68 || res.Removed != 0 {
		t.Fatalf("no-op reindex: %+v", res)
	}

	// Change one file (rename a method), delete one, add one.
	svc := filepath.Join(repo, "payments", "service.go")
	data, _ := os.ReadFile(svc)
	data = []byte(strings.ReplaceAll(string(data), "ProcessPayment", "Pay"))
	if err := os.WriteFile(svc, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(repo, "ratelimit", "limiter.go")); err != nil {
		t.Fatal(err)
	}
	extra := "package payments\n\n// Refund reverses a charge.\nfunc (s *PaymentService) Refund(id string) error { return s.gw.Refund(id) }\n"
	if err := os.WriteFile(filepath.Join(repo, "payments", "refund.go"), []byte(extra), 0o644); err != nil {
		t.Fatal(err)
	}

	res, err = indexer.Reindex(repo, st, indexer.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Files != 2 || res.Unchanged != 66 || res.Removed != 1 {
		t.Fatalf("reindex after changes: %+v", res)
	}
	if syms, _ := st.Lookup("ratelimit.TokenBucket"); len(syms) != 0 {
		t.Error("symbols of a deleted file are still indexed")
	}
	if hits, _ := st.Search("ProcessPayment", store.SearchOptions{}); len(hits) != 0 {
		t.Errorf("renamed method still searchable: %v", hits[0].Qualified)
	}
	pay, err := st.Lookup("payments.PaymentService.Pay")
	if err != nil || len(pay) != 1 {
		t.Fatalf("lookup Pay: %v %v", pay, err)
	}
	// The whole graph is rebuilt from stored call sites, so edges stay
	// consistent: Gateway.Charge is now called from Pay, and checkout.go
	// (unchanged, still calling the old name) no longer links to anything.
	charge, _ := st.Lookup("payments.Gateway.Charge")
	callers, err := st.Callers(charge[0].ID)
	if err != nil || len(callers) != 1 || callers[0].Qualified != "payments.PaymentService.Pay" {
		t.Errorf("callers of Gateway.Charge = %+v, %v", callers, err)
	}
	if callers, _ := st.Callers(pay[0].ID); len(callers) != 0 {
		t.Errorf("stale call site resolved to renamed method: %+v", callers)
	}
	refund, err := st.Lookup("payments.PaymentService.Refund")
	if err != nil || len(refund) != 1 {
		t.Fatalf("new file not indexed: %v %v", refund, err)
	}
	callees, err := st.Callees(refund[0].ID, false)
	if err != nil || len(callees) != 1 || callees[0].Qualified != "payments.Gateway.Refund" {
		t.Errorf("Refund callees = %+v, %v", callees, err)
	}
}

// TestStoredOptionsKeepFileSet guards against incremental runs silently
// changing which files are indexed: an index built with --include-tests and
// --exclude must keep that file set when reindex or watch run later with
// the stored options.
func TestStoredOptionsKeepFileSet(t *testing.T) {
	repo := copyTree(t, "../../testdata/sample")
	st, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	if opts, err := indexer.StoredOptions(st); err != nil || opts.IncludeTests || len(opts.Exclude) != 0 {
		t.Fatalf("empty index: options %+v, %v; want zero options", opts, err)
	}
	want := indexer.Options{IncludeTests: true, Exclude: []string{"py"}}
	res, err := indexer.Index(repo, st, want)
	if err != nil {
		t.Fatal(err)
	}
	// 64 default files + 3 Go, Java and TypeScript test files - 9 files
	// under py/ (8 Python files and a .env; the Python test file is under
	// py/ too).
	if res.Files != 58 {
		t.Fatalf("indexed %d files, want 58", res.Files)
	}
	got, err := indexer.StoredOptions(st)
	if err != nil {
		t.Fatal(err)
	}
	if !got.IncludeTests || len(got.Exclude) != 1 || got.Exclude[0] != "py" || got.MaxFileBytes != 0 {
		t.Fatalf("stored options = %+v, want %+v", got, want)
	}

	// Touch a file and re-index the way watch does: nothing may be removed
	// or added besides the changed file.
	svc := filepath.Join(repo, "payments", "service.go")
	data, _ := os.ReadFile(svc)
	if err := os.WriteFile(svc, append(data, "\n// edited\n"...), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err = indexer.Reindex(repo, st, got)
	if err != nil {
		t.Fatal(err)
	}
	if res.Files != 1 || res.Unchanged != 57 || res.Removed != 0 {
		t.Fatalf("reindex with stored options: %+v; want 1 changed, 57 unchanged, 0 removed", res)
	}
}

func TestWatchPicksUpChanges(t *testing.T) {
	repo := copyTree(t, "../../testdata/sample")
	st, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := indexer.Index(repo, st, indexer.Options{}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan indexer.Result, 1)
	go indexer.Watch(ctx, repo, st, indexer.Options{}, 20*time.Millisecond, func(r indexer.Result, err error) {
		if err == nil {
			select {
			case done <- r:
			default:
			}
		}
	})
	time.Sleep(50 * time.Millisecond)
	src := "package payments\n\n// Audit records a charge.\nfunc Audit(id string) {}\n"
	if err := os.WriteFile(filepath.Join(repo, "payments", "audit.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-done:
		if r.Files != 1 {
			t.Errorf("watch re-indexed %d files, want 1", r.Files)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("watch did not re-index the new file")
	}
	if syms, _ := st.Lookup("payments.Audit"); len(syms) != 1 {
		t.Error("new symbol not searchable after watch re-index")
	}
}

// TestWatchCatchesUpOnStart checks that edits made while nothing was
// watching are indexed as soon as Watch starts, without waiting for another
// edit.
func TestWatchCatchesUpOnStart(t *testing.T) {
	repo := copyTree(t, "../../testdata/sample")
	st, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := indexer.Index(repo, st, indexer.Options{}); err != nil {
		t.Fatal(err)
	}
	src := "package payments\n\n// Audit records a charge.\nfunc Audit(id string) {}\n"
	if err := os.WriteFile(filepath.Join(repo, "payments", "audit.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan indexer.Result, 1)
	// A long interval: only the catch-up run can index the file in time.
	go indexer.Watch(ctx, repo, st, indexer.Options{}, time.Hour, func(r indexer.Result, err error) {
		if err == nil {
			done <- r
		}
	})
	select {
	case r := <-done:
		if r.Files != 1 {
			t.Errorf("catch-up re-indexed %d files, want 1", r.Files)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("watch did not catch up on an edit made before it started")
	}
	if syms, _ := st.Lookup("payments.Audit"); len(syms) != 1 {
		t.Error("file edited before watch started is not indexed")
	}
}

// TestWatchRetriesFailedReindex checks that a re-index that fails is tried
// again on the next tick even though nothing changed since: here the
// catch-up run fails because another connection holds SQLite's write lock,
// and the file edited before Watch started must be indexed once it is
// released.
func TestWatchRetriesFailedReindex(t *testing.T) {
	if os.Getenv("CODEWEFT_TEST_POSTGRES") != "" {
		t.Skip("SQLite's write lock")
	}
	repo := copyTree(t, "../../testdata/sample")
	db := filepath.Join(t.TempDir(), "index.db")
	st, err := store.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := indexer.Index(repo, st, indexer.Options{}); err != nil {
		t.Fatal(err)
	}
	src := "package payments\n\n// Audit records a charge.\nfunc Audit(id string) {}\n"
	if err := os.WriteFile(filepath.Join(repo, "payments", "audit.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	// Another writer holds the database.
	raw, err := sql.Open("sqlite3", db+"?_busy_timeout=1")
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	lock, err := raw.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if _, err := lock.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	failed, done := make(chan error, 1), make(chan indexer.Result, 1)
	go indexer.Watch(ctx, repo, st, indexer.Options{}, 20*time.Millisecond, func(r indexer.Result, err error) {
		if err != nil {
			select {
			case failed <- err:
			default:
			}
			return
		}
		select {
		case done <- r:
		default:
		}
	})
	select {
	case <-failed:
	case <-time.After(15 * time.Second):
		t.Fatal("the catch-up re-index did not fail while the database was locked")
	}
	if _, err := lock.ExecContext(ctx, "ROLLBACK"); err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-done:
		if r.Files != 1 {
			t.Errorf("retry re-indexed %d files, want 1", r.Files)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("watch did not retry the failed re-index")
	}
	if syms, _ := st.Lookup("payments.Audit"); len(syms) != 1 {
		t.Error("file edited before watch started is not indexed after the retry")
	}
}

func TestEndpointsAndOverview(t *testing.T) {
	st := indexSample(t)
	eps, err := st.ListEndpoints(store.EndpointFilter{})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range eps {
		got = append(got, fmt.Sprintf("%s %s -> %s [%s] %s", e.Method, e.Path, e.Handler, e.Framework, e.HandlerLocation))
	}
	want := []string{
		"GET /admin/orders/:id -> web/src/orders/controller.AdminController.show [nestjs] web/src/orders/controller.ts:9",
		"POST /api/v1/checkout -> checkout.handleCheckout [net/http] checkout/http.go:23",
		// Spring: paths from constants, under the service's context path.
		"POST /api/v1/items -> com.shop.catalog.ItemController.create [spring] java-catalog/com/shop/catalog/ItemController.java:21",
		"GET /api/v1/items/{id} -> com.shop.catalog.ItemController.get [spring] java-catalog/com/shop/catalog/ItemController.java:16",
		"GET /api/v1/items/{id} -> com.shop.stock.StockController.level [spring] java-stock/com/shop/stock/StockController.java:12",
		"GET /api/v1/orders/{id} -> checkout.Handler.getOrder [net/http] checkout/http.go:27",
		"GET /inventory/stock/{sku} -> py.inventory.api.get_stock [fastapi] py/inventory/api.py:9",
		"POST /inventory/stock/{sku}/reserve -> py.inventory.api.reserve [fastapi] py/inventory/api.py:15",
		"POST /orders -> com.shop.orders.OrderController.place [spring] java/com/shop/orders/OrderController.java:19",
		"GET /orders/{id} -> com.shop.orders.OrderController.get [spring] java/com/shop/orders/OrderController.java:25",
		// An inline handler has no symbol: list_apis shows where it is registered.
		"POST /web/orders -> web/src/server.<inline handler> [express] ",
		"GET /web/orders/:id -> web/src/server.getOrder [express] web/src/server.ts:9",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("endpoints:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	o, err := st.BuildOverview(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(o.Languages) != 5 || o.Endpoints != 12 {
		t.Errorf("overview languages=%v endpoints=%d", o.Languages, o.Endpoints)
	}
	entries := map[string]bool{}
	for _, e := range o.EntryPoints {
		entries[e.Qualified] = true
	}
	if !entries["checkout/cmd/server/main.main"] || !entries["py.inventory.api.__main__"] {
		t.Errorf("entry points = %+v", o.EntryPoints)
	}
}

// TestReindexUpdatesTypeHierarchy checks that the type hierarchy follows
// an incremental re-index: a changed signature removes an implementation,
// and relations declared in unchanged files stay.
func TestReindexUpdatesTypeHierarchy(t *testing.T) {
	repo := copyTree(t, "../../testdata/sample")
	st, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := indexer.Index(repo, st, indexer.Options{}); err != nil {
		t.Fatal(err)
	}
	implements := func(sub, super string) bool {
		t.Helper()
		syms, err := st.Lookup(super)
		if err != nil || len(syms) != 1 {
			t.Fatalf("lookup %s: %v %v", super, syms, err)
		}
		subs, err := st.Subtypes(syms[0].ID, 5)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range subs {
			if s.Qualified == sub {
				return true
			}
		}
		return false
	}
	if !implements("payments.StripeGateway", "payments.Gateway") {
		t.Fatal("StripeGateway should implement Gateway before the change")
	}

	svc := filepath.Join(repo, "payments", "service.go")
	data, _ := os.ReadFile(svc)
	changed := strings.Replace(string(data), "func (g *StripeGateway) Refund(chargeID string) error", "func (g *StripeGateway) Refund(chargeID int) error", 1)
	if changed == string(data) {
		t.Fatal("fixture changed: StripeGateway.Refund not found")
	}
	if err := os.WriteFile(svc, []byte(changed), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := indexer.Reindex(repo, st, indexer.Options{})
	if err != nil || res.Files != 1 {
		t.Fatalf("reindex: %+v, %v", res, err)
	}
	if implements("payments.StripeGateway", "payments.Gateway") {
		t.Error("StripeGateway.Refund(int) no longer matches Gateway, but the implementation is still listed")
	}
	if !implements("com.shop.orders.CountingOrderRepository", "com.shop.orders.OrderRepository") {
		t.Error("a relation declared in an unchanged file was lost")
	}
}

// TestTestsFor checks which tests are found to exercise a symbol: directly,
// through the repository's own callers, and through helpers in test files.
func TestTestsFor(t *testing.T) {
	st := indexSample(t)
	tests := func(name string) string {
		t.Helper()
		syms, err := st.Lookup(name)
		if err != nil || len(syms) == 0 {
			t.Fatalf("lookup %s: %v %v", name, syms, err)
		}
		refs, total, err := st.TestsFor(syms[0].ID, 3, 3, 50)
		if err != nil {
			t.Fatal(err)
		}
		if total != len(refs) {
			t.Errorf("%s: total %d, listed %d", name, total, len(refs))
		}
		var out []string
		for _, r := range refs {
			mark := ""
			if r.ThroughInterface {
				mark = " through interface"
			}
			out = append(out, fmt.Sprintf("%s[%d via %s%s]", r.Qualified, r.Distance, r.Via, mark))
		}
		return strings.Join(out, " ")
	}
	for _, c := range []struct{ name, want string }{
		// Direct, and through the test helper allowTwice.
		{"ratelimit.TokenBucket.Allow", "ratelimit.TestAllow[1 via ratelimit.TokenBucket.Allow] ratelimit.TestBurst[2 via ratelimit.TokenBucket.Allow]"},
		// Direct, and through Allow -> refillLocked -> refill in the code
		// under test. Testable is not a test.
		{"ratelimit.refill", "ratelimit.TestRefill[1 via ratelimit.refill] ratelimit.TestAllow[3 via ratelimit.TokenBucket.Allow] ratelimit.TestBurst[4 via ratelimit.TokenBucket.Allow]"},
		// Java: through OrderService.place, and through the newService helper
		// for the constructor.
		{"com.shop.billing.Billing.charge", "com.shop.orders.OrderServiceTest.placeCreatesAnOrder[2 via com.shop.orders.OrderService.place]"},
		{"com.shop.orders.OrderService.OrderService", "com.shop.orders.OrderServiceTest.placeCreatesAnOrder[2 via com.shop.orders.OrderService.OrderService]"},
		// Python: a module-level test and a test method in a class.
		{"py.inventory.stock.StockService.reserve", "py.inventory.test_stock.test_reserve_fails_without_stock[1 via py.inventory.stock.StockService.reserve]"},
		// reserve -> ItemRepository.get -> Item: the reserve test counts too.
		{"py.inventory.models.Item", "py.inventory.test_stock.TestItem.test_item_keeps_count[1 via py.inventory.models.Item] py.inventory.test_stock.test_reserve_fails_without_stock[3 via py.inventory.stock.StockService.reserve]"},
		{"payments.Gateway.Charge", ""},
		// Through the interface: place calls repo.save on an injected
		// OrderRepository, which both repositories implement.
		{"com.shop.orders.InMemoryOrderRepository.save", "com.shop.orders.OrderServiceTest.placeCreatesAnOrder[2 via com.shop.orders.OrderService.place through interface]"},
		{"com.shop.orders.CountingOrderRepository.save", "com.shop.orders.OrderServiceTest.placeCreatesAnOrder[2 via com.shop.orders.OrderService.place through interface]"},
	} {
		if got := tests(c.name); got != c.want {
			t.Errorf("tests for %s:\n got: %s\nwant: %s", c.name, got, c.want)
		}
	}
	// Test code stays out of search and lookup.
	if hits, _ := st.Search("allowTwice", store.SearchOptions{}); len(hits) != 0 {
		t.Errorf("test helper is searchable: %v", hits[0].Qualified)
	}
	if syms, _ := st.Lookup("TestAllow"); len(syms) != 0 {
		t.Error("test function is a symbol")
	}
}

// TestIncludeTestsSwitch checks that re-indexing with --include-tests makes
// unchanged test files searchable, and that switching back hides them.
func TestIncludeTestsSwitch(t *testing.T) {
	repo := copyTree(t, "../../testdata/sample")
	st, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	searchable := func() bool {
		hits, _ := st.Search("allowTwice", store.SearchOptions{})
		return len(hits) > 0
	}
	if _, err := indexer.Index(repo, st, indexer.Options{}); err != nil {
		t.Fatal(err)
	}
	if searchable() {
		t.Fatal("test helper searchable without --include-tests")
	}
	res, err := indexer.Reindex(repo, st, indexer.Options{IncludeTests: true})
	if err != nil || res.Files != 4 {
		t.Fatalf("switching to --include-tests should re-index the 4 test files: %+v %v", res, err)
	}
	if !searchable() {
		t.Error("test helper not searchable with --include-tests")
	}
	syms, _ := st.Lookup("ratelimit.TokenBucket.Allow")
	if refs, _, _ := st.TestsFor(syms[0].ID, 3, 3, 50); len(refs) != 2 {
		t.Errorf("tests for Allow with --include-tests: %+v", refs)
	}
	if _, err := indexer.Reindex(repo, st, indexer.Options{}); err != nil {
		t.Fatal(err)
	}
	if searchable() {
		t.Error("test helper still searchable after switching back")
	}
}

// TestPythonReExports checks that a call through a package that re-exports
// a name (requests.get, defined as requests.api.get and imported into
// requests/__init__.py) resolves to the definition, from code and tests.
func TestPythonReExports(t *testing.T) {
	repo := t.TempDir()
	write := func(rel, src string) {
		t.Helper()
		p := filepath.Join(repo, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("pkg/__init__.py", "from .api import get\n")
	write("pkg/api.py", "def get(url):\n    return request('GET', url)\n\n\ndef request(method, url):\n    return None\n")
	write("app.py", "import pkg\n\n\ndef main():\n    pkg.get('x')\n")
	write("tests/test_api.py", "import pkg\n\n\ndef test_get():\n    pkg.get('x')\n")
	st, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := indexer.Index(repo, st, indexer.Options{}); err != nil {
		t.Fatal(err)
	}
	main, _ := st.Lookup("app.main")
	callees, err := st.Callees(main[0].ID, false)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range callees {
		got = append(got, c.Qualified+"["+c.Confidence+"]")
	}
	if strings.Join(got, " ") != "pkg.api.get[exact]" {
		t.Errorf("app.main callees = %v; want the exact pkg.api.get", got)
	}
	req, _ := st.Lookup("pkg.api.request")
	tests, _, err := st.TestsFor(req[0].ID, 3, 3, 10)
	if err != nil || len(tests) != 1 || tests[0].Qualified != "tests.test_api.test_get" || tests[0].Distance != 2 {
		t.Errorf("tests for pkg.api.request = %+v, %v; want tests.test_api.test_get at distance 2", tests, err)
	}
}

// TestBuildOutputDirs checks that directories named like build output are
// skipped, unless they are Go packages (as Go's own go/build is), and that
// --exclude still skips them.
func TestBuildOutputDirs(t *testing.T) {
	repo := t.TempDir()
	write := func(rel, src string) {
		t.Helper()
		p := filepath.Join(repo, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module example.com/m\n\ngo 1.24\n")
	write("go/build/build.go", "package build\n\n// Import finds a package.\nfunc Import() {}\n")
	write("app/build/generated/Gen.java", "package gen;\n\nclass Gen {}\n")
	write("lib/dist/bundle.py", "def bundled():\n    pass\n")
	write("target/classes/A.java", "package a;\n\nclass A {}\n")

	index := func(opts indexer.Options) map[string]bool {
		t.Helper()
		st, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		if _, err := indexer.Index(repo, st, opts); err != nil {
			t.Fatal(err)
		}
		all, err := st.All()
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]bool{}
		for _, s := range all {
			got[s.File] = true
		}
		return got
	}
	got := index(indexer.Options{})
	if !got["go/build/build.go"] {
		t.Error("a Go package in a directory named build was skipped")
	}
	for _, f := range []string{"app/build/generated/Gen.java", "lib/dist/bundle.py", "target/classes/A.java"} {
		if got[f] {
			t.Errorf("build output %s was indexed", f)
		}
	}
	if got := index(indexer.Options{Exclude: []string{"build"}}); got["go/build/build.go"] {
		t.Error("--exclude build should skip go/build too")
	}
}

// TestSuperAndModulePathCalls covers calls the resolver used to drop or
// guess: super calls in Java and Python, and Python calls through a
// dotted module path.
func TestSuperAndModulePathCalls(t *testing.T) {
	repo := t.TempDir()
	write := func(rel, src string) {
		t.Helper()
		p := filepath.Join(repo, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("j/Base.java", `package j;
class Base {
    Base(int x) {}
    void close() {}
}
interface Named {
    default String name() { return "n"; }
}
class Middle extends Base {
    Middle() { super(1); }
}
class Leaf extends Middle implements Named {
    Leaf() { this(2); }
    Leaf(int y) { super(); }
    void close() { super.close(); }
    public String name() { return Named.super.name(); }
    public String toString() { return super.toString(); }
}
class Repo extends org.springframework.data.Repository {
    void save() { super.save(); }
}
class Outer {
    static class Inner {
        void open() {}
    }
}
class Sub extends Outer.Inner {
    void open() { super.open(); }
}
`)
	write("p/base.py", "class Base:\n    def get(self):\n        return 1\n\n\nclass Child(Base):\n    def get(self):\n        return super(Child, self).get()\n")
	write("pkg/__init__.py", "from .api import get\n")
	write("pkg/api.py", "def get():\n    return None\n")
	write("pkg/models.py", "class Response:\n    pass\n")
	write("app.py", "import os\nimport pkg\nimport pkg.models\n\n\nclass Paths:\n    def join(self):\n        pass\n\n\ndef main():\n    pkg.models.Response()\n    os.path.join('a', 'b')\n")
	st, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := indexer.Index(repo, st, indexer.Options{}); err != nil {
		t.Fatal(err)
	}
	callees := func(name string) string {
		t.Helper()
		syms, err := st.Lookup(name)
		if err != nil || len(syms) == 0 {
			t.Fatalf("lookup %s: %v %v", name, syms, err)
		}
		var out []string
		for _, s := range syms { // overloaded constructors share a name
			refs, err := st.Callees(s.ID, true)
			if err != nil {
				t.Fatal(err)
			}
			for _, r := range refs {
				out = append(out, r.Qualified+"["+r.Confidence+"]")
			}
		}
		return strings.Join(out, " ")
	}
	for _, c := range []struct{ name, want string }{
		// super.close() on Leaf finds Base.close two levels up.
		{"j.Leaf.close", "j.Base.close[exact]"},
		// Named.super.name() calls the interface's default method.
		{"j.Leaf.name", "j.Named.name[exact]"},
		// super.toString() looks in the superclass chain only, never in
		// the class's own interfaces (Named has no toString anyway), and
		// that chain ends at Object, which is not indexed: no edge.
		{"j.Leaf.toString", ""},
		// super(1) calls Base's constructor; Leaf's constructors call
		// this(2), and super() into Middle's constructor.
		{"j.Middle.Middle", "j.Base.Base[exact]"},
		{"j.Leaf.Leaf", "j.Leaf.Leaf[exact] j.Middle.Middle[exact]"},
		// A nested superclass written as Outer.Inner.
		{"j.Sub.open", "j.Outer.Inner.open[exact]"},
		// A supertype outside the repository: an external reference.
		{"j.Repo.save", "org.springframework.data.Repository.save[external]"},
		// Python's super(Cls, self) form.
		{"p.base.Child.get", "p.base.Base.get[exact]"},
		// A module path rooted at an import resolves, and os.path.join is
		// external instead of matching the repository's only join method.
		{"app.main", "pkg.models.Response[exact] os.path.join[external]"},
	} {
		if got := callees(c.name); got != c.want {
			t.Errorf("callees of %s:\n got: %s\nwant: %s", c.name, got, c.want)
		}
	}
}

// TestGeneratedCode checks that generated files are indexed, flagged and
// ranked after hand-written code, and left out with SkipGenerated.
func TestGeneratedCode(t *testing.T) {
	st := indexSample(t)
	hits, err := st.Search("helper", store.SearchOptions{})
	if err != nil || len(hits) == 0 {
		t.Fatalf("search: %v %v", hits, err)
	}
	last := hits[len(hits)-1]
	if last.Qualified != "ratelimit.GeneratedHelper" || !last.Generated {
		t.Errorf("generated code should come last and be flagged: %+v", hits)
	}
	for _, h := range hits[:len(hits)-1] {
		if h.Generated {
			t.Errorf("%s flagged as generated", h.Qualified)
		}
	}

	st2, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	res, err := indexer.Index("../../testdata/sample", st2, indexer.Options{SkipGenerated: true})
	if err != nil || res.Files != 63 || res.Skipped != 1 {
		t.Fatalf("SkipGenerated: %+v %v; want 63 files, 1 skipped", res, err)
	}
	if syms, _ := st2.Lookup("ratelimit.GeneratedHelper"); len(syms) != 0 {
		t.Error("generated symbol indexed with SkipGenerated")
	}
}

// TestPlatform checks that Go files are indexed for one build
// configuration, so declarations of the same name for different platforms
// are not merged.
func TestPlatform(t *testing.T) {
	repo := t.TempDir()
	write := func(rel, src string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, rel), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module example.com/m\n\ngo 1.24\n")
	write("conn.go", "package m\n\n// Conn is a connection.\ntype Conn interface{ Close() error }\n\nfunc use(c Conn) { c.Close() }\n")
	write("conn_linux.go", "package m\n\nfunc open() string { return linuxName() }\n\nfunc linuxName() string { return \"l\" }\n")
	write("conn_windows.go", "package m\n\nfunc open() string { return windowsName() }\n\nfunc windowsName() string { return \"w\" }\n")
	write("stub.go", "//go:build nethttpomit\n\npackage m\n\n// Conn is a stub with the interface's name.\ntype Conn struct{}\n")
	callees := func(platform string) string {
		t.Helper()
		st, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		if _, err := indexer.Index(repo, st, indexer.Options{Platform: platform}); err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, name := range []string{"m.open", "m.use"} {
			syms, _ := st.Lookup(name)
			for _, s := range syms {
				refs, _ := st.Callees(s.ID, false)
				for _, r := range refs {
					out = append(out, s.Qualified+"->"+r.Qualified)
				}
			}
		}
		conn, _ := st.Lookup("m.Conn")
		for _, c := range conn {
			out = append(out, "Conn:"+c.Kind)
		}
		return strings.Join(out, " ")
	}
	// The stub's build tag is never set, so Conn stays an interface.
	if got := callees("linux/amd64"); got != "m.open->m.linuxName m.use->m.Conn.Close Conn:interface" {
		t.Errorf("linux/amd64: %s", got)
	}
	if got := callees("windows/amd64"); got != "m.open->m.windowsName m.use->m.Conn.Close Conn:interface" {
		t.Errorf("windows/amd64: %s", got)
	}
	// "all" merges both platforms' open, and the stub.
	if got := callees("all"); !strings.Contains(got, "m.open->m.linuxName") || !strings.Contains(got, "m.open->m.windowsName") || !strings.Contains(got, "Conn:struct") {
		t.Errorf("all: %s", got)
	}
	if _, err := indexer.Index(repo, nil, indexer.Options{Platform: "linux"}); err == nil || !strings.Contains(err.Error(), "GOOS/GOARCH") {
		t.Errorf("invalid platform: %v", err)
	}
}

// TestGoExpressionTypes covers receivers whose type the index works out
// from declarations: anonymous struct and interface types, generic type
// parameters, and locals that shadow a package.
func TestGoExpressionTypes(t *testing.T) {
	repo := t.TempDir()
	write := func(rel, src string) {
		t.Helper()
		p := filepath.Join(repo, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module example.com/m\n\ngo 1.24\n")
	write("lock/lock.go", "package lock\n\n// Mutex locks.\ntype Mutex struct{}\n\nfunc (m *Mutex) Lock() {}\n\n// Counter counts.\ntype Counter struct{}\n\nfunc (c *Counter) Add(n int) int { return n }\n")
	write("app/app.go", `package app

import (
	"example.com/m/lock"
)

// Point is implemented by curve points.
type Point[P any] interface {
	Add(p P) P
	Bytes() []byte
}

// Curve works on points of type P.
type Curve[P Point[P]] struct{ base P }

func (c *Curve[P]) Double(p P) []byte {
	return p.Add(p).Bytes()
}

func Sum[P Point[P]](a, b P) []byte {
	return a.Add(b).Bytes()
}

var registry struct {
	lock.Mutex
	stats struct{ calls lock.Counter }
}

func Register() {
	registry.Lock()
	registry.stats.calls.Add(1)
	var r interface{ lock.Mutex }
	_ = r
}

func Shadow() {
	lock := lock.Counter{}
	lock.Add(2)
}

func (c *Curve[P]) newPoint() P { return c.base }

func (c *Curve[P]) Fresh() []byte {
	return c.newPoint().Bytes()
}

// Node is a syntax tree node.
type Node interface{ Pos() int }

// Ident is a name.
type Ident struct{}

func (Ident) Pos() int    { return 1 }
func (Ident) Name() string { return "x" }

// Lit is a literal.
type Lit struct{}

func (Lit) Pos() int { return 2 }

func Visit(n Node) {
	switch x := n.(type) {
	case Ident:
		x.Name()
	case Lit, nil:
		x.Pos()
	}
}

// List visits its items.
type List []Ident

func (l List) Names() {
	for _, l := range l {
		l.Name()
	}
}
`)
	st, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := indexer.Index(repo, st, indexer.Options{Platform: "linux/amd64"}); err != nil {
		t.Fatal(err)
	}
	callees := func(name string) string {
		t.Helper()
		syms, err := st.Lookup(name)
		if err != nil || len(syms) != 1 {
			t.Fatalf("lookup %s: %v %v", name, syms, err)
		}
		refs, err := st.Callees(syms[0].ID, true)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, r := range refs {
			out = append(out, r.Qualified+"["+r.Confidence+"]")
		}
		return strings.Join(out, " ")
	}
	for _, c := range []struct{ name, want string }{
		// A type parameter has its constraint's methods; Add returns P, so
		// .Bytes() is looked up on the constraint again, never as an
		// external "app.P.Bytes".
		{"app.Curve.Double", "app.Point.Bytes[exact] app.Point.Add[exact]"},
		{"app.Sum", "app.Point.Bytes[exact] app.Point.Add[exact]"},
		// An anonymous struct: a method of its embedded type, and a field
		// chain through a nested anonymous struct.
		{"app.Register", "lock.Mutex.Lock[exact] lock.Counter.Add[exact]"},
		// The local named lock is defined by this statement: on its right,
		// lock is still the package.
		{"app.Shadow", "lock.Counter.Add[exact]"},
		// A generic receiver's method returning P: P's constraint.
		{"app.Curve.Fresh", "app.Point.Bytes[exact] app.Curve.newPoint[exact]"},
		// A type switch: x is Ident in its case, and n's type (Node) in a
		// case listing several types.
		{"app.Visit", "app.Ident.Name[exact] app.Node.Pos[exact]"},
		// The loop variable l shadows the receiver l inside the loop.
		{"app.List.Names", "app.Ident.Name[exact]"},
	} {
		if got := callees(c.name); got != c.want {
			t.Errorf("callees of %s:\n got: %s\nwant: %s", c.name, got, c.want)
		}
	}
}

// TestStdModuleQualifiers checks that, in a tree declaring module std
// (GOROOT/src), an import of a package whose name differs from its
// directory (math/rand/v2 holds package rand) resolves.
func TestStdModuleQualifiers(t *testing.T) {
	repo := t.TempDir()
	write := func(rel, src string) {
		t.Helper()
		p := filepath.Join(repo, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module std\n\ngo 1.24\n")
	write("math/rand/v2/rand.go", "package rand\n\n// Uint64 returns a number.\nfunc Uint64() uint64 { return 4 }\n")
	write("app/app.go", "package app\n\nimport \"math/rand/v2\"\n\nfunc Roll() uint64 { return rand.Uint64() }\n")
	st, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := indexer.Index(repo, st, indexer.Options{Platform: "linux/amd64"}); err != nil {
		t.Fatal(err)
	}
	roll, _ := st.Lookup("app.Roll")
	refs, err := st.Callees(roll[0].ID, true)
	if err != nil || len(refs) != 1 || refs[0].Qualified != "math/rand/v2/rand.Uint64" || refs[0].External {
		t.Errorf("app.Roll callees = %+v, %v; want the internal math/rand/v2/rand.Uint64", refs, err)
	}
}

// TestJavaScopes covers how Java resolves names the way javac does:
// inherited and enclosing-class methods called without a receiver, nested
// types named without their outer class, member types inherited from a
// supertype, type variables, java.lang, and implicit super() calls.
func TestJavaScopes(t *testing.T) {
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, "j"), 0o755); err != nil {
		t.Fatal(err)
	}
	src := `package j;
class Base {
    Base() {}
    int size() { return 0; }
    static class Entry { void touch() {} }
}
class Outer {
    static void check() {}
    class Inner extends Base {
        Inner() { }
        int count() { check(); return size(); }
        void entry() { new Entry().touch(); }
    }
    static class Form { Form() {} }
    Object writeReplace() { return new Form(); }
}
class Box<T extends Base> {
    T item;
    int total(T t) { return t.size(); }
    String name() { return String.valueOf(1); }
}
class Hasher {
    Hasher putBytes(byte[] b) { return this; }
}
class Murmur extends Hasher {
    Hasher putBytes(byte[] b, int off, int len) { return this; }
    Hasher putString(String s) { return putBytes(s.getBytes()); }
}
class Uses {
    Base base() { return new Base(); }
    int chain() { return base().size(); }
    void fail(java.util.List<Base> items) {
        try { chain(); } catch (IllegalStateException e) { e.getMessage(); }
        for (Base b : items) { b.size(); }
        items.get(0).size();
        getClass().getSimpleName();
        Runnable r = new Runnable() { public void run() {} };
    }
}
`
	if err := os.WriteFile(filepath.Join(repo, "j", "All.java"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := indexer.Index(repo, st, indexer.Options{}); err != nil {
		t.Fatal(err)
	}
	callees := func(name string) string {
		t.Helper()
		syms, err := st.Lookup(name)
		if err != nil || len(syms) == 0 {
			t.Fatalf("lookup %s: %v %v", name, syms, err)
		}
		var out []string
		for _, s := range syms {
			refs, err := st.Callees(s.ID, true)
			if err != nil {
				t.Fatal(err)
			}
			for _, r := range refs {
				out = append(out, r.Qualified+"["+r.Confidence+"]")
			}
		}
		return strings.Join(out, " ")
	}
	for _, c := range []struct{ name, want string }{
		// check() is the enclosing class's; size() is inherited from Base.
		{"j.Outer.Inner.count", "j.Outer.check[exact] j.Base.size[exact]"},
		// Entry is a member type Inner inherits from Base; the method on
		// the new object is found from the object's type.
		{"j.Outer.Inner.entry", "j.Base.Entry.touch[exact] j.Base.Entry[exact]"},
		// Inner's constructor calls Base's implicitly.
		{"j.Outer.Inner.Inner", "j.Base.Base[exact]"},
		// Form is Outer's nested class, named without Outer.
		{"j.Outer.writeReplace", "j.Outer.Form.Form[exact]"},
		// T is bounded by Base; String is java.lang.String.
		{"j.Box.total", "j.Base.size[exact]"},
		{"j.Box.name", "java.lang.String.valueOf[external]"},
		// putBytes(x) with one argument is the superclass's overload.
		{"j.Murmur.putString", "j.Hasher.putBytes[exact] java.lang.String.getBytes[external]"},
		// base() returns Base, so .size() is Base.size.
		{"j.Uses.chain", "j.Base.size[exact] j.Uses.base[exact]"},
		// A catch parameter and a for-each variable have their declared
		// types; items.get(0) is a value of an outside type, so its size()
		// is not guessed; getClass() is Object's; new Runnable() { ... }
		// calls nothing of the interface.
		{"j.Uses.fail", "j.Uses.chain[exact] j.Base.size[exact] java.lang.IllegalStateException.getMessage[external] " +
			"java.util.List.get[external] java.lang.Class.getSimpleName[external] java.lang.Object.getClass[external]"},
	} {
		if got := callees(c.name); got != c.want {
			t.Errorf("callees of %s:\n got: %s\nwant: %s", c.name, got, c.want)
		}
	}
}

// TestPythonTypes covers Python receivers typed from return annotations,
// assignments, module functions and class names.
func TestPythonTypes(t *testing.T) {
	repo := t.TempDir()
	write := func(rel, src string) {
		t.Helper()
		p := filepath.Join(repo, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("app/adapters.py", "class BaseAdapter:\n    def __init__(self):\n        pass\n\n    def send(self, req):\n        pass\n\n\nclass HTTPAdapter(BaseAdapter):\n    def __init__(self):\n        BaseAdapter.__init__(self)\n")
	write("app/sessions.py", `from .adapters import BaseAdapter, HTTPAdapter


def default_adapter() -> BaseAdapter:
    return HTTPAdapter()


class Session:
    def get_adapter(self, url) -> BaseAdapter:
        return HTTPAdapter()

    def send(self, req):
        adapter = self.get_adapter(req)
        adapter.send(req)
        data = {}
        data.update(req)

    def send_default(self, req):
        default_adapter().send(req)
`)
	st, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := indexer.Index(repo, st, indexer.Options{}); err != nil {
		t.Fatal(err)
	}
	callees := func(name string) string {
		t.Helper()
		syms, err := st.Lookup(name)
		if err != nil || len(syms) != 1 {
			t.Fatalf("lookup %s: %v %v", name, syms, err)
		}
		refs, err := st.Callees(syms[0].ID, false)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, r := range refs {
			out = append(out, r.Qualified+"["+r.Confidence+"]")
		}
		return strings.Join(out, " ")
	}
	for _, c := range []struct{ name, want string }{
		// get_adapter() and default_adapter() return BaseAdapter; a dict's
		// update is not guessed to be anything of the repository.
		{"app.sessions.Session.send", "app.sessions.Session.get_adapter[exact] app.adapters.BaseAdapter.send[exact]"},
		{"app.sessions.Session.send_default", "app.adapters.BaseAdapter.send[exact] app.sessions.default_adapter[exact]"},
		// BaseAdapter.__init__(self) through the class name.
		{"app.adapters.HTTPAdapter.__init__", "app.adapters.BaseAdapter.__init__[exact]"},
	} {
		if got := callees(c.name); got != c.want {
			t.Errorf("callees of %s:\n got: %s\nwant: %s", c.name, got, c.want)
		}
	}
}

// TestHTTPLinks checks the HTTP contracts of the fixture: routes in Go,
// Java and Python, and client calls between them (net/http, Feign,
// RestTemplate, requests), linked by path pattern and method.
func TestHTTPLinks(t *testing.T) {
	st := indexSample(t)
	rows, err := st.Contracts(store.ContractHTTP)
	if err != nil {
		t.Fatal(err)
	}
	ends := make([]links.End, len(rows))
	for i, r := range rows {
		ends[i] = links.End{ContractRow: r}
	}
	res := links.Match(ends)
	var got []string
	for _, l := range res.Links {
		got = append(got, fmt.Sprintf("%s %s: %s -> %s [%s]", l.To.Method, l.To.Name, l.From.Symbol, l.To.Symbol, l.Confidence))
	}
	want := []string{
		"POST /api/v1/checkout: com.shop.orders.CheckoutClient.checkout -> checkout.handleCheckout [exact]",
		// TypeScript, its base URL from process.env.CHECKOUT_URL set in web/.env.
		"POST /api/v1/checkout: web/src/api/client.checkout -> checkout.handleCheckout [exact]",
		// Calls naming the catalog service reach only its route; the one
		// naming no service reaches both services on the path.
		"GET /api/v1/items/*: com.shop.stock.CatalogApi.item -> com.shop.catalog.ItemController.get [exact]",
		"GET /api/v1/items/*: com.shop.stock.CatalogClient.anywhere -> com.shop.catalog.ItemController.get [pattern]",
		"GET /api/v1/items/*: com.shop.stock.CatalogClient.anywhere -> com.shop.stock.StockController.level [pattern]",
		"GET /api/v1/items/*: com.shop.stock.CatalogClient.item -> com.shop.catalog.ItemController.get [pattern]",
		"GET /api/v1/orders/*: com.shop.orders.CheckoutOrders.find -> checkout.Handler.getOrder [pattern]",
		"GET /inventory/stock/*: checkout.stockLevel -> py.inventory.api.get_stock [pattern]",
		"POST /inventory/stock/*/reserve: checkout.reserveRequest -> py.inventory.api.reserve [pattern]",
		"POST /orders: py.inventory.api.place_order -> com.shop.orders.OrderController.place [pattern]",
		// The base URL from os.Getenv("ORDERS_URL"), set in checkout/.env.
		"GET /orders/*: checkout.orderStatus -> com.shop.orders.OrderController.get [pattern]",
		"GET /orders/*: web/src/api/client.javaOrder -> com.shop.orders.OrderController.get [pattern]",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("links:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if len(res.Unmatched) != 0 {
		t.Errorf("unmatched uses: %+v", res.Unmatched)
	}
	// The web shop's own routes are called by browsers, not by indexed code.
	var unused []string
	for _, p := range res.Unreferring {
		unused = append(unused, p.Method+" "+p.Name)
	}
	if strings.Join(unused, ", ") != "POST /api/v1/items, GET /admin/orders/*, POST /web/orders, GET /web/orders/*" {
		t.Errorf("unused routes: %v", unused)
	}
}

// TestTemporalLinks links the workflows and activities of the three SDKs
// in the fixture, across languages: a Java workflow starts the Go one by
// name, the Go workflow runs a Python activity, a Python workflow starts
// the Java one by its annotated name.
func TestTemporalLinks(t *testing.T) {
	st := indexSample(t)
	var ends []links.End
	for _, kind := range []string{store.ContractTemporalWorkflow, store.ContractTemporalActivity} {
		rows, err := st.Contracts(kind)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			ends = append(ends, links.End{ContractRow: r})
		}
	}
	res := links.Match(ends)
	var got []string
	for _, l := range res.Links {
		got = append(got, fmt.Sprintf("%s %s [%s]: %s -> %s at %s:%d", l.To.Kind, l.To.Name, l.To.Detail,
			l.From.Symbol, l.To.Symbol, l.To.File, l.To.Line))
	}
	want := []string{
		"temporal-activity ChargeCard [billing]: com.shop.orders.BillingWorkflowImpl.bill -> com.shop.orders.BillingActivitiesImpl.chargeCard at java/com/shop/orders/BillingWorkflow.java:46",
		"temporal-activity NotifyCustomer []: fulfillment.ShipOrder -> py.inventory.notify.notify_customer at py/inventory/notify.py:6",
		"temporal-activity Release [fulfillment]: fulfillment.ReturnOrder -> fulfillment.Activities.Release at fulfillment/workflow.go:35",
		"temporal-activity Reserve [fulfillment]: fulfillment.ShipOrder -> fulfillment.Activities.Reserve at fulfillment/workflow.go:32",
		"temporal-activity notify_customer []: py.inventory.notify.RestockWorkflow.run -> py.inventory.notify.notify_customer at py/inventory/notify.py:6",
		"temporal-workflow BillingWorkflow [billing]: com.shop.orders.BillingStarter.start -> com.shop.orders.BillingWorkflowImpl.bill at java/com/shop/orders/BillingWorkflow.java:37",
		"temporal-workflow RestockWorkflow []: py.inventory.notify.restock -> py.inventory.notify.RestockWorkflow.run at py/inventory/notify.py:15",
		"temporal-workflow ShipOrder [fulfillment]: com.shop.orders.BillingWorkflowImpl.bill -> fulfillment.ShipOrder at fulfillment/workflow.go:13",
		"temporal-workflow ShipOrder [fulfillment]: fulfillment.StartShipping -> fulfillment.ShipOrder at fulfillment/workflow.go:13",
		"temporal-workflow bill-order [billing]: py.inventory.notify.RestockWorkflow.run -> com.shop.orders.BillingWorkflowImpl.bill at java/com/shop/orders/BillingWorkflow.java:37",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("links:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if len(res.Unmatched) != 0 {
		t.Errorf("unmatched uses: %+v", res.Unmatched)
	}
	// Nothing starts the return workflow or the refund activity; the
	// unexported audit method is not an activity, and the interfaces'
	// copies are reported at their implementations, not twice.
	var unused []string
	for _, p := range res.Unreferring {
		unused = append(unused, p.Name+" "+p.Symbol)
	}
	wantUnused := "ReturnOrder fulfillment.ReturnOrder, process-return fulfillment.ReturnOrder, " +
		"RefundCard com.shop.orders.BillingActivitiesImpl.refundCard, refund com.shop.orders.BillingActivitiesImpl.refundCard"
	if strings.Join(unused, ", ") != wantUnused {
		t.Errorf("providers without uses: %s\nwant: %s", strings.Join(unused, ", "), wantUnused)
	}
}

// TestPythonLocalImport is the regression test for a module imported inside
// a block (`if __name__ == "__main__": import uvicorn`) taken for an object
// whose method could be matched by name: uvicorn.run(app) was linked to the
// repository's only method named run.
func TestPythonLocalImport(t *testing.T) {
	st := indexSample(t)
	syms, err := st.Lookup("py.inventory.api.__main__")
	if err != nil || len(syms) != 1 {
		t.Fatalf("lookup: %v %v", syms, err)
	}
	callees, err := st.Callees(syms[0].ID, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range callees {
		if c.Qualified == "py.inventory.notify.RestockWorkflow.run" {
			t.Errorf("uvicorn.run linked to %s", c.Qualified)
		}
	}
}

// TestGRPCLinks links gRPC clients to servers across the fixture's three
// languages, with the services' full names from the .proto files.
func TestGRPCLinks(t *testing.T) {
	st := indexSample(t)
	rows, err := st.Contracts(store.ContractGRPC)
	if err != nil {
		t.Fatal(err)
	}
	ends := make([]links.End, len(rows))
	for i, r := range rows {
		ends[i] = links.End{ContractRow: r}
	}
	res := links.Match(ends)
	var got []string
	for _, l := range res.Links {
		got = append(got, fmt.Sprintf("%s [%s]: %s -> %s at %s:%d", l.To.Name, l.To.Detail, l.From.Symbol, l.To.Symbol, l.To.File, l.To.Line))
	}
	want := []string{
		"InventoryService/GetStock [shop.inventory.v1.InventoryService]: checkout.available -> py.inventory.grpc_api.InventoryServicer.GetStock at py/inventory/grpc_api.py:10",
		"InventoryService/GetStock [shop.inventory.v1.InventoryService]: com.shop.orders.RefundServer.refund -> py.inventory.grpc_api.InventoryServicer.GetStock at py/inventory/grpc_api.py:10",
		"InventoryService/Reserve [shop.inventory.v1.InventoryService]: checkout.stockClient.hold -> py.inventory.grpc_api.InventoryServicer.Reserve at py/inventory/grpc_api.py:13",
		"InventoryService/Reserve [shop.inventory.v1.InventoryService]: com.shop.orders.RefundServer.restock -> py.inventory.grpc_api.InventoryServicer.Reserve at py/inventory/grpc_api.py:13",
		"OrderService/GetOrder [shop.orders.v1.OrderService]: py.inventory.grpc_api.OrdersClient.order -> checkout.orderServer.GetOrder at checkout/grpc.go:18",
		"RefundService/Refund [shop.orders.v1.RefundService]: py.inventory.grpc_api.refund -> com.shop.orders.RefundServer.refund at java/com/shop/orders/RefundServer.java:20",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("links:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if len(res.Unmatched) != 0 {
		t.Errorf("unmatched uses: %+v", res.Unmatched)
	}
	// Close is a method of the Go server but not an RPC, _audit is private,
	// and withDeadlineAfter configures a Java stub: none is a contract.
	if len(res.Unreferring) != 1 || res.Unreferring[0].Symbol != "checkout.orderServer.ListOrders" {
		t.Errorf("providers without uses: %+v", res.Unreferring)
	}

	// A Go call on a client of unknown type is never matched by name to a
	// method of another language (here the Python servicer's GetStock).
	syms, err := st.Lookup("checkout.available")
	if err != nil || len(syms) != 1 {
		t.Fatalf("lookup: %v %v", syms, err)
	}
	callees, err := st.Callees(syms[0].ID, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range callees {
		if strings.HasPrefix(c.Qualified, "py.") {
			t.Errorf("Go call linked to %s", c.Qualified)
		}
	}
}

func TestParseProto(t *testing.T) {
	src, err := os.ReadFile("../../testdata/sample/proto/orders.proto")
	if err != nil {
		t.Fatal(err)
	}
	fr, err := indexer.ParseProto("proto/orders.proto", src)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range fr.Symbols {
		got = append(got, fmt.Sprintf("%s %s %q %q", s.Kind, s.Qualified, s.Signature, s.Doc))
	}
	want := []string{
		`service shop.orders.v1.OrderService "service OrderService" "OrderService reads orders; served by checkout (Go)."`,
		`rpc shop.orders.v1.OrderService.GetOrder "rpc GetOrder(GetOrderRequest) returns (Order)" ""`,
		`rpc shop.orders.v1.OrderService.ListOrders "rpc ListOrders(ListOrdersRequest) returns (stream Order)" ""`,
		`service shop.orders.v1.RefundService "service RefundService" "RefundService refunds orders; served by the Java orders service."`,
		`rpc shop.orders.v1.RefundService.Refund "rpc Refund(RefundRequest) returns (Order)" ""`,
		`message shop.orders.v1.GetOrderRequest "message GetOrderRequest" ""`,
		`message shop.orders.v1.ListOrdersRequest "message ListOrdersRequest" ""`,
		`message shop.orders.v1.RefundRequest "message RefundRequest" ""`,
		`message shop.orders.v1.Order "message Order" ""`,
		`message shop.orders.v1.Order.Line "message Line" "Line is one item of the order."`,
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("symbols:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if fr.File.Package != "shop.orders.v1" || fr.File.Lang != "proto" {
		t.Errorf("file: %+v", fr.File)
	}
}

// TestKafkaLinks links Kafka producers to the consumers of their topics
// across the fixture's three languages and five client libraries.
func TestKafkaLinks(t *testing.T) {
	st := indexSample(t)
	rows, err := st.Contracts(store.ContractKafka)
	if err != nil {
		t.Fatal(err)
	}
	ends := make([]links.End, len(rows))
	for i, r := range rows {
		ends[i] = links.End{ContractRow: r}
	}
	res := links.Match(ends)
	var got []string
	for _, l := range res.Links {
		got = append(got, fmt.Sprintf("%s [%s]: %s -> %s at %s:%d (%s)", l.To.Name, l.To.Detail, l.From.Symbol, l.To.Symbol,
			l.To.File, l.To.Line, l.Confidence))
	}
	want := []string{
		// A topic read from configuration: ${inventory.topic} in Java is
		// inventory.restock in java/application.yml, which the Python
		// consumer reads from RESTOCK_TOPIC in py/.env.
		"inventory.restock [inventory-restock]: com.shop.orders.OrderEvents.requestRestock -> py.inventory.events.consume_restock_requests at py/inventory/events.py:24 (exact)",
		"inventory.restock [audit]: com.shop.orders.OrderEvents.requestRestock -> com.shop.orders.OrderEvents.audit at java/com/shop/orders/OrderEvents.java:29 (exact)",
		// kafka-go producer (package kafka from the path kafka-go) to a
		// Spring listener and a kafka-python consumer, one per group.
		"orders.placed [billing]: checkout.publishOrderPlaced -> com.shop.orders.OrderEvents.onOrderPlaced at java/com/shop/orders/OrderEvents.java:20 (exact)",
		"orders.placed [inventory]: checkout.publishOrderPlaced -> py.inventory.events.consume_orders at py/inventory/events.py:8 (exact)",
		// kafkajs (TypeScript) producer and consumer.
		"orders.placed [billing]: web/src/events.announce -> com.shop.orders.OrderEvents.onOrderPlaced at java/com/shop/orders/OrderEvents.java:20 (exact)",
		"orders.placed [inventory]: web/src/events.announce -> py.inventory.events.consume_orders at py/inventory/events.py:8 (exact)",
		// KafkaTemplate with a constant topic to a sarama consumer group,
		// reported at its handler's ConsumeClaim.
		"payments.settled []: com.shop.orders.OrderEvents.onOrderPlaced -> checkout.paymentHandler.ConsumeClaim at checkout/events.go:27 (exact)",
		// confluent-kafka (Python, a self attribute) to confluent-kafka-go.
		"stock.changed []: py.inventory.events.StockEvents.publish -> checkout.watchStock at checkout/events.go:37 (exact)",
		"stock.changed [web]: py.inventory.events.StockEvents.publish -> web/src/events.followStock at web/src/events.ts:12 (exact)",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("links:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if len(res.Unmatched) != 0 || len(res.Unreferring) != 0 {
		t.Errorf("unmatched uses %+v, providers %+v", res.Unmatched, res.Unreferring)
	}
}

// TestKafkaForms covers producer and consumer forms found in real code:
// a topic list held in a variable, a KafkaTemplate passed to a lambda by
// executeInTransaction, and sendDefault's configured topic.
func TestKafkaForms(t *testing.T) {
	contracts := func(fr *indexer.FileResult, err error) string {
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, c := range fr.Contracts {
			if c.Kind == store.ContractKafka {
				out = append(out, fmt.Sprintf("%s %s by %s exact=%v", c.Role, c.Name, c.Symbol, c.Exact))
			}
		}
		return strings.Join(out, "; ")
	}
	goSrc := `package events

import "github.com/confluentinc/confluent-kafka-go/v2/kafka"

func consume(c *kafka.Consumer) error {
	topic := "go-test-topic"
	topics := []string{topic, "audit"}
	return c.SubscribeTopics(topics, nil)
}

func produce(p *kafka.Producer) error {
	topic := "go-test-topic"
	return p.Produce(&kafka.Message{TopicPartition: kafka.TopicPartition{Topic: &topic}}, nil)
}
`
	want := "provides go-test-topic by events.consume exact=true; provides audit by events.consume exact=true; " +
		"uses go-test-topic by events.produce exact=true"
	if got := contracts(indexer.ParseGo("events/events.go", []byte(goSrc))); got != want {
		t.Errorf("Go:\n got %s\nwant %s", got, want)
	}
	javaSrc := `package com.example;

import org.springframework.kafka.core.KafkaTemplate;

public class Sender {
    private KafkaTemplate<Object, Object> template;

    public void sendAll(java.util.List<String> foos) {
        this.template.executeInTransaction(kafkaTemplate -> {
            foos.forEach(foo -> kafkaTemplate.send("topic2", foo));
            return null;
        });
        template.sendDefault("x");
    }
}
`
	want = "uses topic2 by com.example.Sender.sendAll exact=true; " +
		"uses ${spring.kafka.template.default-topic} by com.example.Sender.sendAll exact=false"
	if got := contracts(indexer.ParseJava("com/example/Sender.java", []byte(javaSrc))); got != want {
		t.Errorf("Java:\n got %s\nwant %s", got, want)
	}
}

// dumpIndex lists everything derived from a repository that an
// incremental run must keep equal to a full build: symbols with their
// lines and docs, call edges, test edges, type edges, routes and contracts,
// by name rather than by id.
func dumpIndex(t *testing.T, db string) string {
	t.Helper()
	if os.Getenv("CODEWEFT_TEST_POSTGRES") != "" {
		return "" // reads the SQLite file directly; the comparison is SQLite-only
	}
	conn, err := sql.Open("sqlite3", "file:"+db+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	var b strings.Builder
	for _, q := range []string{
		`SELECT f.path || ' ' || s.qualified || ' ' || s.kind || ' ' || s.start_line || '-' || s.end_line || ' ' || s.doc || ' ' || length(s.body)
			FROM symbols s JOIN files f ON f.id = s.file_id`,
		`SELECT s.qualified || ' -> ' || COALESCE(t.qualified, e.to_ref) || ' ' || e.line || ' ' || e.confidence
			FROM edges e JOIN symbols s ON s.id = e.from_id LEFT JOIN symbols t ON t.id = e.to_id`,
		`SELECT tf.qualified || ' -> ' || COALESCE(s.qualified, tt.qualified) || ' ' || te.line FROM test_edges te
			JOIN test_funcs tf ON tf.id = te.from_test LEFT JOIN symbols s ON s.id = te.to_id LEFT JOIN test_funcs tt ON tt.id = te.to_test`,
		`SELECT tf.qualified || ' ' || tf.line || ' ' || tf.entry FROM test_funcs tf`,
		`SELECT s.qualified || ' ' || e.how || ' ' || COALESCE(t.qualified, e.super_ref) FROM type_edges e
			JOIN symbols s ON s.id = e.sub_id LEFT JOIN symbols t ON t.id = e.super_id`,
		`SELECT method || ' ' || path || ' ' || handler || ' ' || line FROM endpoints`,
		`SELECT kind || ' ' || role || ' ' || name || ' ' || symbol || ' ' || line || ' ' || detail || ' ' || target FROM contracts`,
	} {
		rows, err := conn.Query(q)
		if err != nil {
			t.Fatal(err)
		}
		var lines []string
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				t.Fatal(err)
			}
			lines = append(lines, s)
		}
		rows.Close()
		sort.Strings(lines)
		b.WriteString(strings.Join(lines, "\n") + "\n--\n")
	}
	return b.String()
}

// TestIncrementalMatchesFullBuild edits a copy of the fixture step by step
// and checks after each re-index that the index equals a full build of the
// same tree, and that edits keeping every file's declarations take the
// partial path (only the edited files' calls resolved again).
func TestIncrementalMatchesFullBuild(t *testing.T) {
	repo := copyTree(t, "../../testdata/sample")
	db := filepath.Join(t.TempDir(), "index.db")
	st, err := store.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := indexer.Index(repo, st, indexer.Options{}); err != nil {
		t.Fatal(err)
	}
	replace := func(file, old, new string) {
		t.Helper()
		p := filepath.Join(repo, file)
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), old) {
			t.Fatalf("%s: %q not found", file, old)
		}
		if err := os.WriteFile(p, []byte(strings.Replace(string(data), old, new, 1)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	steps := []struct {
		name    string
		edit    func()
		partial bool
	}{
		{"no change", func() {}, true},
		{"Go body: new call, lines shifted", func() {
			replace("checkout/checkout.go", "// Order is a paid cart.", "\n\n// Order is a paid cart.")
			replace("checkout/checkout.go", "	return &Order{ID:", "	audit()\n	return &Order{ID:")
		}, true},
		{"Go test body: calls a helper", func() {
			replace("ratelimit/limiter_test.go", "	if refill(0, 1, 0) != 0 {", "	_ = allowTwice(&TokenBucket[string]{})\n	if refill(0, 1, 0) != 0 {")
		}, true},
		{"Java and Python bodies, two files at once", func() {
			replace("java/com/shop/orders/OrderService.java", `        System.out.println("placed " + order.id());`,
				`        System.out.println("placed " + order.id());
        repo.save(order);`)
			replace("py/inventory/stock.py", "    def _log(self, sku, qty):\n", "    def _log(self, sku, qty):\n        _enough(None, qty)\n")
		}, true},
		{"doc comment", func() {
			replace("checkout/checkout.go", "// Checkout charges the customer", "// Checkout remits the customer")
		}, true},
		{"new function: declarations change", func() {
			replace("checkout/checkout.go", "func newOrder(", "func Refund(id string) error { return nil }\n\nfunc newOrder(")
		}, false},
		{"file removed", func() {
			if err := os.Remove(filepath.Join(repo, "py/inventory/notify.py")); err != nil {
				t.Fatal(err)
			}
		}, false},
	}
	for _, step := range steps {
		step.edit()
		res, err := indexer.Reindex(repo, st, indexer.Options{})
		if err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		if res.Partial != step.partial {
			t.Errorf("%s: partial = %v, want %v (%+v)", step.name, res.Partial, step.partial, res)
		}
		fullDB := filepath.Join(t.TempDir(), "full.db")
		full, err := store.Open(fullDB)
		if err != nil {
			t.Fatal(err)
		}
		fres, err := indexer.Index(repo, full, indexer.Options{})
		full.Close()
		if err != nil {
			t.Fatal(err)
		}
		if res.Edges != fres.Edges {
			t.Errorf("%s: %d resolved edges, full build %d", step.name, res.Edges, fres.Edges)
		}
		if got, want := dumpIndex(t, db), dumpIndex(t, fullDB); got != want {
			t.Errorf("%s: index differs from a full build:\n%s", step.name, lineDiff(got, want))
		}
	}
	// The new doc comment is searchable.
	if hits, err := st.Search("remits", store.SearchOptions{}); err != nil || len(hits) == 0 || hits[0].Qualified != "checkout.Checkout" {
		t.Errorf("search for the edited doc: %+v %v", hits, err)
	}
}

// lineDiff lists the lines only in got (+) or only in want (-).
func lineDiff(got, want string) string {
	count := map[string]int{}
	for _, l := range strings.Split(want, "\n") {
		count[l]++
	}
	var out []string
	for _, l := range strings.Split(got, "\n") {
		if count[l] > 0 {
			count[l]--
		} else {
			out = append(out, "+ "+l)
		}
	}
	for l, n := range count {
		for ; n > 0; n-- {
			out = append(out, "- "+l)
		}
	}
	sort.Strings(out)
	return strings.Join(out, "\n")
}

func TestParseConfig(t *testing.T) {
	parse := func(rel, src string) string {
		t.Helper()
		fr, err := indexer.ParseConfig(rel, []byte(src))
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, p := range fr.Properties {
			out = append(out, fmt.Sprintf("%s=%s [%s]", p.Key, p.Value, p.Profile))
		}
		return strings.Join(out, "; ")
	}
	yml := `app:
  orders:
    topic: orders.placed   # a comment
    url: "http://orders:8080/api"
  queues: [audit, billing]
  list:
    - a
    - 'b'
  auth-token: xyz
spring.kafka.bootstrap-servers: kafka:9092
---
spring:
  config:
    activate:
      on-profile: prod
app.orders.topic: prod.orders
`
	want := "app.orders.topic=orders.placed []; app.orders.url=http://orders:8080/api []; app.queues=audit,billing []; " +
		"app.list=a,b []; spring.kafka.bootstrap-servers=kafka:9092 []; " +
		"spring.config.activate.on-profile=prod [prod]; app.orders.topic=prod.orders [prod]"
	if got := parse("src/main/resources/application.yml", yml); got != want {
		t.Errorf("yaml:\n got %s\nwant %s", got, want)
	}
	props := "# comment\n! also\norders.topic = orders.placed\nlong.value=a,\\\n  b\ndb.password=secret\n"
	if got, want := parse("application-dev.properties", props), "orders.topic=orders.placed [dev]; long.value=a,b [dev]"; got != want {
		t.Errorf("properties:\n got %s\nwant %s", got, want)
	}
	env := "# comment\nexport ORDERS_TOPIC=\"orders.placed\"\nBASE_URL=http://api:8080 # trailing\nGITHUB_TOKEN=ghp_x\nEMPTY=\n"
	if got, want := parse(".env.staging", env), "ORDERS_TOPIC=orders.placed [staging]; BASE_URL=http://api:8080 [staging]; EMPTY= [staging]"; got != want {
		t.Errorf(".env:\n got %s\nwant %s", got, want)
	}
}

// TestMessagingLinks links RabbitMQ, SQS and Pub/Sub producers to their
// consumers across the fixture's languages, through RabbitMQ bindings and
// Pub/Sub subscriptions declared in code, and a queue URL set in a .env.
func TestMessagingLinks(t *testing.T) {
	st := indexSample(t)
	var ends []links.End
	for _, kind := range []string{store.ContractAMQP, store.ContractSQS, store.ContractPubSub} {
		rows, err := st.Contracts(kind)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			ends = append(ends, links.End{ContractRow: r})
		}
	}
	res := links.Match(ends)
	var got []string
	for _, l := range res.Links {
		s := fmt.Sprintf("%s %s: %s -> %s", l.To.Kind, l.To.Name, l.From.Symbol, l.To.Symbol)
		if l.Via != "" {
			s += " via " + l.Via
		}
		got = append(got, s)
	}
	want := []string{
		`amqp billing-orders: checkout.announceOrder -> com.shop.orders.BrokerConsumers.bill via exchange orders, key "order.*" bound to queue billing-orders by com.shop.orders.BrokerConsumers.bill`,
		"amqp emails: py.inventory.broker.send_email -> com.shop.orders.BrokerConsumers.email",
		`amqp inventory-audit: checkout.announceOrder -> py.inventory.broker.audit_orders via exchange orders, key "#" bound to queue inventory-audit by py.inventory.broker.audit_orders`,
		"pubsub invoices-audit: checkout.publishInvoice -> com.shop.orders.BrokerConsumers.auditInvoices via subscription invoices-audit of topic invoices, created by com.shop.orders.BrokerConsumers.auditInvoices",
		"pubsub invoices-inventory: checkout.publishInvoice -> py.inventory.broker.reserve_invoiced_stock via subscription invoices-inventory of topic invoices, created by py.inventory.broker.reserve_invoiced_stock",
		"sqs shipments: checkout.requestShipment -> com.shop.orders.BrokerConsumers.ship",
		"sqs shipments: py.inventory.broker.ship -> com.shop.orders.BrokerConsumers.ship",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("links:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if len(res.Unmatched) != 0 || len(res.Unreferring) != 0 {
		t.Errorf("unmatched uses %+v, providers %+v", res.Unmatched, res.Unreferring)
	}
}

// TestTableLinks checks the database tables of the fixture's ledger: JPA
// entities and a MongoDB document, Spring Data repositories with derived,
// inherited and @Query methods, and the code calling them.
func TestTableLinks(t *testing.T) {
	st := indexSample(t)
	rows, err := st.Contracts(store.ContractTable)
	if err != nil {
		t.Fatal(err)
	}
	var ends []links.End
	for _, r := range rows {
		ends = append(ends, links.End{ContractRow: r})
	}
	res := links.Match(ends)
	var got []string
	for _, l := range res.Links {
		got = append(got, fmt.Sprintf("%s <- %s %s (%s, %s)", l.To.Name, l.From.Symbol, l.From.Method, l.From.Detail, l.Confidence))
	}
	want := []string{
		"audit_events <- com.shop.ledger.AuditEventRepository  (Spring Data repository, exact)",
		"audit_events <- com.shop.ledger.Ledger.record write (through AuditEventRepository.insert, exact)",
		"order_line <- com.shop.ledger.Ledger.lineItems read (through OrderRecordRepository.lines, exact)",
		"order_line <- com.shop.ledger.OrderRecordRepository.lines read (native @Query, exact)",
		"orders <- com.shop.ledger.Ledger.count read (through OrderRecordRepository.count, exact)",
		"orders <- com.shop.ledger.Ledger.forCustomer read (through OrderRecordRepository.findByCustomerId, exact)",
		"orders <- com.shop.ledger.Ledger.lineItems read (through OrderRecordRepository.lines, exact)",
		"orders <- com.shop.ledger.Ledger.paid write (through OrderRecordRepository.markPaid, exact)",
		"orders <- com.shop.ledger.Ledger.record write (through OrderRecordRepository.save, exact)",
		"orders <- com.shop.ledger.OrderRecordRepository  (Spring Data repository, exact)",
		"orders <- com.shop.ledger.OrderRecordRepository.large read (@Query, exact)",
		"orders <- com.shop.ledger.OrderRecordRepository.lines read (native @Query, exact)",
		"orders <- com.shop.ledger.OrderRecordRepository.markPaid write (native @Query, exact)",
		// @Document("receipts"): the collection named without a key.
		"receipts <- com.shop.ledger.ReceiptRepository  (Spring Data repository, exact)",
		"receipts <- com.shop.ledger.RefundService.refund write (through ReceiptRepository.save, exact)",
		// A repository through the ledger's own generic base, and a query held
		// in a constant of another class, with a parameter named :from.
		"refunds <- com.shop.ledger.RefundRepository  (Spring Data repository, exact)",
		"refunds <- com.shop.ledger.RefundRepository.recent read (native @Query, exact)",
		"refunds <- com.shop.ledger.RefundService.recent read (through RefundRepository.recent, exact)",
		"refunds <- com.shop.ledger.RefundService.refund write (through RefundRepository.save, exact)",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("table links:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	var providers []string
	for _, r := range rows {
		if r.Role == store.RoleProvides {
			providers = append(providers, r.Name+" "+r.Symbol+" ("+r.Detail+")")
		}
	}
	if p := strings.Join(providers, ", "); p != "audit_events com.shop.ledger.AuditEvent (MongoDB collection), "+
		"order_line com.shop.ledger.OrderLine (JPA entity OrderLine), orders com.shop.ledger.OrderRecord (JPA entity OrderRecord), "+
		"receipts com.shop.ledger.Receipt (MongoDB collection), refunds com.shop.ledger.Refund (JPA entity Refund)" {
		t.Errorf("providers: %s", p)
	}
	// The inherited save is an external call now, not a guess by name.
	syms, _ := st.Lookup("com.shop.ledger.Ledger.record")
	callees, err := st.Callees(syms[0].ID, true)
	ext := ""
	for _, c := range callees {
		if c.External {
			ext += c.Qualified + " "
		}
	}
	if err != nil || ext != "org.springframework.data.repository.CrudRepository.save org.springframework.data.mongodb.repository.MongoRepository.insert " {
		t.Errorf("callees of Ledger.record: %+v %v", callees, err)
	}
}

func TestSQLTables(t *testing.T) {
	for _, c := range []struct {
		stmt string
		jpql bool
		want string
	}{
		{"SELECT o FROM Order o JOIN FETCH o.lines WHERE o.id = :id", true, "Order read"},
		{"select * from public.orders o left join order_line l on l.order_id = o.id", false, "orders read, order_line read"},
		{"UPDATE orders SET status = 'PAID' WHERE id = ?1", false, "orders write"},
		{"DELETE FROM Order o WHERE o.total = 0", true, "Order write"},
		{"INSERT INTO audit (id) SELECT id FROM orders", false, "audit write, orders read"},
		{`SELECT "Orders".id FROM "Orders"`, false, "orders read"},
		{"SELECT x FROM (SELECT 1) t", false, ""},
		{"SELECT * FROM orders WHERE created BETWEEN :from AND :to", false, "orders read"},
		{"SELECT COUNT(*) FROM (SELECT a FROM x_owner UNION SELECT a FROM y_owner) t", false, "x_owner read, y_owner read"},
		{"DELETE FROM orders WHERE id IN (SELECT order_id FROM refunds)", false, "orders write, refunds read"},
	} {
		var got []string
		for _, t := range indexer.SQLTables(c.stmt, c.jpql) {
			got = append(got, t.Name+" "+t.Access)
		}
		if g := strings.Join(got, ", "); g != c.want {
			t.Errorf("SQLTables(%q) = %q, want %q", c.stmt, g, c.want)
		}
	}
	for in, want := range map[string]string{"OrderLine": "order_line", "orders": "orders", "ORDERS": "orders",
		"tbl_Orders": "tbl_orders", "Order2Item": "order2_item"} {
		if got := store.PhysicalName(in); got != want {
			t.Errorf("PhysicalName(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestSpringRoutes checks Spring routes whose paths come from constants of
// other classes (a static import, Paths.ITEMS, an interface's constant)
// and from the service's context path, and that a call naming its service
// links only to that service's routes.
func TestSpringRoutes(t *testing.T) {
	st := indexSample(t)
	eps, err := st.ListEndpoints(store.EndpointFilter{Path: "/items"})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range eps {
		got = append(got, e.Method+" "+e.Path+" "+e.Handler)
	}
	want := "POST /api/v1/items com.shop.catalog.ItemController.create, " +
		"GET /api/v1/items/{id} com.shop.catalog.ItemController.get, " +
		"GET /api/v1/items/{id} com.shop.stock.StockController.level"
	if g := strings.Join(got, ", "); g != want {
		t.Errorf("routes:\n got: %s\nwant: %s", g, want)
	}
	rows, err := st.Contracts(store.ContractHTTP)
	if err != nil {
		t.Fatal(err)
	}
	var ends []links.End
	for _, r := range rows {
		ends = append(ends, links.End{ContractRow: r})
	}
	got = nil
	for _, l := range links.Match(ends).Links {
		if strings.HasPrefix(l.From.Symbol, "com.shop.stock.") {
			got = append(got, l.From.Symbol+" -> "+l.To.Symbol+" ("+l.To.Service+")")
		}
	}
	want = "com.shop.stock.CatalogApi.item -> com.shop.catalog.ItemController.get (catalog)\n" +
		// No service named: both services serving the path.
		"com.shop.stock.CatalogClient.anywhere -> com.shop.catalog.ItemController.get (catalog)\n" +
		"com.shop.stock.CatalogClient.anywhere -> com.shop.stock.StockController.level (stock)\n" +
		"com.shop.stock.CatalogClient.item -> com.shop.catalog.ItemController.get (catalog)"
	if g := strings.Join(got, "\n"); g != want {
		t.Errorf("links:\n%s\nwant:\n%s", g, want)
	}
	// The orders service's routes get neither service's context path.
	eps, _ = st.ListEndpoints(store.EndpointFilter{Path: "/orders/{id}"})
	found := false
	for _, e := range eps {
		if e.Handler == "com.shop.orders.OrderController.get" {
			found = e.Path == "/orders/{id}"
		}
	}
	if !found {
		t.Errorf("orders routes: %+v", eps)
	}
}

// TestLombokAndReferences checks calls of members Lombok generates
// (accessors, builders, constructors), method references and calls inside
// anonymous classes.
func TestLombokAndReferences(t *testing.T) {
	st := indexSample(t)
	callees := func(name string) string {
		t.Helper()
		syms, err := st.Lookup(name)
		if err != nil || len(syms) != 1 {
			t.Fatalf("lookup %s: %v %v", name, syms, err)
		}
		refs, err := st.Callees(syms[0].ID, false)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, r := range refs {
			out = append(out, strings.TrimPrefix(r.Qualified, "com.shop.ledger."))
		}
		return strings.Join(out, " ")
	}
	for _, c := range []struct{ name, want string }{
		{"com.shop.ledger.InvoiceService.total", "Invoice.getCents"}, // Invoice::getCents
		{"com.shop.ledger.InvoiceService.draft", "Invoice.InvoiceBuilder.build Invoice.InvoiceBuilder.cents Invoice.InvoiceBuilder.id Invoice.builder"},
		{"com.shop.ledger.InvoiceService.pay", "Invoice.setPaid InvoiceService.audit"},
		{"com.shop.ledger.InvoiceService.settled", "Invoice.isPaid"},                            // a boolean's getter
		{"com.shop.ledger.InvoiceService.customerName", "Customer.getName Invoice.getCustomer"}, // @Value, through a getter's type
		{"com.shop.ledger.InvoiceService.later", "InvoiceService.pay"},                          // inside new Runnable() { ... }
		{"com.shop.ledger.InvoiceService.payer", "InvoiceService.pay"},                          // this::pay
	} {
		if got := callees(c.name); got != c.want {
			t.Errorf("callees of %s:\n got: %s\nwant: %s", c.name, got, c.want)
		}
	}
	// What Lombok generates, and what it leaves alone.
	syms, err := st.Lookup("com.shop.ledger.Invoice.getId")
	if err != nil || len(syms) != 1 || !strings.Contains(syms[0].Body, "draft") {
		t.Errorf("written getId replaced: %+v %v", syms, err)
	}
	for name, want := range map[string]bool{
		"com.shop.ledger.Invoice.setId": true, "com.shop.ledger.Invoice.getNotes": true,
		"com.shop.ledger.Invoice.setNotes":  false, // final and initialized
		"com.shop.ledger.Customer.setName":  false, // @Value
		"com.shop.ledger.Customer.Customer": true,
	} {
		syms, _ := st.Lookup(name)
		if (len(syms) > 0) != want {
			t.Errorf("%s generated: %v, want %v", name, len(syms) > 0, want)
		}
	}
	ctors, _ := st.Lookup("com.shop.ledger.Invoice.Invoice")
	var sigs []string
	for _, c := range ctors {
		sigs = append(sigs, c.Signature)
	}
	if got := strings.Join(sigs, "; "); got != "public Invoice(); public Invoice(String id, long cents, boolean paid, Customer customer)" {
		t.Errorf("constructors: %s", got)
	}
}

// TestTypeScript checks the TypeScript call graph of the fixture's web
// service: calls through an imported function, a field typed in a
// constructor, super, a module-level variable, and the tests reaching it.
func TestTypeScript(t *testing.T) {
	st := indexSample(t)
	for _, c := range []struct{ from, to string }{
		{"web/src/orders/service.OrderService.place", "web/src/api/client.checkout"},                             // imported function
		{"web/src/orders/service.OrderService.place", "web/src/orders/repository.OrderRepository.save"},          // this.repo, typed in the constructor
		{"web/src/orders/repository.CountingRepository.save", "web/src/orders/repository.MemoryRepository.save"}, // super.save
		{"web/src/server.getOrder", "web/src/orders/service.OrderService.lookup"},                                // a module-level const service = new OrderService()
		{"web/src/orders/controller.AdminController.show", "web/src/orders/service.OrderService.lookup"},
	} {
		syms, err := st.Lookup(c.from)
		if err != nil || len(syms) != 1 {
			t.Fatalf("lookup %s: %v %v", c.from, syms, err)
		}
		callees, err := st.Callees(syms[0].ID, false)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, ref := range callees {
			if ref.Qualified == c.to {
				found = ref.Confidence == "exact"
			}
		}
		if !found {
			t.Errorf("%s -> %s: no exact edge (callees %+v)", c.from, c.to, callees)
		}
	}
	// The interface method's implementations, through implements.
	syms, _ := st.Lookup("web/src/orders/repository.OrderRepository.save")
	impls, err := st.MethodImplementations(syms[0], 5)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, l := range impls {
		got = append(got, l.Qualified)
	}
	if strings.Join(got, ",") != "web/src/orders/repository.MemoryRepository.save,web/src/orders/repository.CountingRepository.save" {
		t.Errorf("implementations: %v", got)
	}
	// it("...") in service.test.ts is a test reaching the service.
	syms, _ = st.Lookup("web/src/orders/service.OrderService.lookup")
	tests, _, err := st.TestsFor(syms[0].ID, 3, 3, 10)
	if err != nil || len(tests) == 0 || tests[0].Qualified != "web/src/orders/service.test.test:looks up a saved order" {
		t.Errorf("tests of lookup: %+v %v", tests, err)
	}
}

func TestParseJavaScript(t *testing.T) {
	src := `const express = require("express");
const { place } = require("./orders");

/** Starts the server. */
function main() {
  const app = express();
  app.get("/health", (req, res) => res.send("ok"));
  place(1);
}

module.exports = { main };
`
	fr, err := indexer.ParseTypeScript("server.js", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if len(fr.Symbols) != 1 || fr.Symbols[0].Qualified != "server.main" || fr.Symbols[0].Doc != "Starts the server." {
		t.Fatalf("symbols: %+v", fr.Symbols)
	}
	var calls []string
	for _, c := range fr.Calls {
		calls = append(calls, c.Form+":"+c.A+"."+c.B)
	}
	if !strings.Contains(strings.Join(calls, " "), "import:orders.place") || !strings.Contains(strings.Join(calls, " "), "import:express.express") {
		t.Errorf("calls: %v", calls)
	}
	if len(fr.Endpoints) != 1 || fr.Endpoints[0].Path != "/health" || fr.Endpoints[0].Framework != "express" {
		t.Errorf("endpoints: %+v", fr.Endpoints)
	}
}
