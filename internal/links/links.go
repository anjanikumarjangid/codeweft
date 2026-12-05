// Package links matches the contracts of one or more repositories: an HTTP
// client call to the route serving it, a Kafka producer to the consumers of
// its topic, the code starting a Temporal workflow to the workflow.
package links

import (
	"fmt"
	"sort"
	"strings"

	"github.com/anjanikumarjangid/codeweft/internal/store"
)

// End is one side of a link: a contract in a repository.
type End struct {
	Repo string `json:"repo,omitempty"`
	store.ContractRow
}

// Link connects a use to what provides it.
type Link struct {
	From End `json:"from"` // the use: client call, producer, workflow start
	To   End `json:"to"`   // the provider: route, consumer, workflow definition
	// Via names the binding a message went through, for brokers that route
	// (RabbitMQ: an exchange and routing key bound to a queue; Pub/Sub: a
	// subscription of a topic), with the function declaring it.
	Via string `json:"via,omitempty"`
	// Confidence is "exact" when the use's name was written out in full,
	// and "pattern" when parts of it come from values the index cannot see
	// (a base URL from configuration, a path segment from a variable).
	Confidence string `json:"confidence"`
}

// Result is every link between the given contracts, and the uses and
// providers left without a counterpart.
type Result struct {
	Links       []Link `json:"links"`
	Unmatched   []End  `json:"unmatched_uses"`      // calls whose provider is not indexed (or does not exist)
	Unreferring []End  `json:"unmatched_providers"` // routes, consumers, workflows nothing indexed uses
}

// isTemporal reports whether a contract kind is a Temporal one, whose
// Detail is the task queue.
func isTemporal(kind string) bool {
	return kind == store.ContractTemporalWorkflow || kind == store.ContractTemporalActivity
}

// Match links every use to the providers it can reach. An HTTP call links
// to the routes whose pattern its path matches, with a compatible method,
// keeping only the most specific ones (the most segments matched
// literally); other kinds link by equal name, and a Temporal workflow or
// activity also by task queue when both sides name one.
func Match(all []End) Result {
	var uses, provides, binds []End
	for _, e := range all {
		switch e.Role {
		case store.RoleUses:
			uses = append(uses, e)
		case store.RoleProvides:
			provides = append(provides, e)
		case store.RoleBinds:
			binds = append(binds, e)
		}
	}
	res := Result{Links: []Link{}, Unmatched: []End{}, Unreferring: []End{}}
	used := make([]bool, len(provides))
	for _, u := range uses {
		best, matched := -1, []int(nil)
		// A call naming the service it calls (http://catalog/..., a Feign
		// client's name) only reaches the routes of a service of that
		// name, when one is indexed: services often share paths.
		host := ServiceHost(u.Detail)
		named := false
		if u.Kind == store.ContractHTTP && host != "" {
			for _, p := range provides {
				if p.Kind == store.ContractHTTP && servesHost(p, host) {
					named = true
					break
				}
			}
		}
		for i, p := range provides {
			if named && !servesHost(p, host) {
				continue
			}
			if p.Kind != u.Kind {
				continue
			}
			score := 0
			if u.Kind == store.ContractHTTP {
				if u.Method != "" && p.Method != "" && u.Method != p.Method {
					continue
				}
				ok, literal := store.PathsMatch(u.Name, p.Name)
				if !ok {
					continue
				}
				score = literal
			} else if u.Name != p.Name && routed(u, p, binds) == "" {
				continue
			} else if isTemporal(u.Kind) && u.Detail != "" && p.Detail != "" && u.Detail != p.Detail {
				continue // started on another task queue than the worker polls
			}
			switch {
			case score > best:
				best, matched = score, []int{i}
			case score == best:
				matched = append(matched, i)
			}
		}
		if len(matched) == 0 {
			res.Unmatched = append(res.Unmatched, u)
			continue
		}
		// A use naming its code (a workflow function, not just a name)
		// reaches that code when its repository provides it.
		if u.Target != "" {
			var exact []int
			for _, i := range matched {
				p := provides[i]
				if p.Repo == u.Repo && (names(p.Symbol, u.Target) || names(p.Target, u.Target)) {
					exact = append(exact, i)
				}
			}
			if len(exact) > 0 {
				matched = exact
			}
		}
		conf := "exact"
		if !u.Exact {
			conf = "pattern"
		}
		for _, i := range matched {
			used[i] = true
			l := Link{From: u, To: provides[i], Confidence: conf}
			if u.Name != provides[i].Name {
				l.Via = routed(u, provides[i], binds)
			}
			res.Links = append(res.Links, l)
		}
	}
	for i, p := range provides {
		if !used[i] {
			res.Unreferring = append(res.Unreferring, p)
		}
	}
	sort.SliceStable(res.Links, func(i, j int) bool {
		a, b := res.Links[i], res.Links[j]
		if a.To.Kind != b.To.Kind {
			return a.To.Kind < b.To.Kind
		}
		if a.To.Name != b.To.Name {
			return a.To.Name < b.To.Name
		}
		return a.From.Repo+a.From.Symbol < b.From.Repo+b.From.Symbol
	})
	return res
}

// ServiceHost returns the service a URL names: the first label of its
// host, lower-cased (http://catalog-service:8080/x -> catalog-service), or
// "" when it names none (a path only, localhost, an IP address, a
// placeholder or a part not known).
func ServiceHost(url string) string {
	i := strings.Index(url, "://")
	if i < 0 {
		return ""
	}
	host := url[i+3:]
	if j := strings.IndexAny(host, "/?#"); j >= 0 {
		host = host[:j]
	}
	if j := strings.LastIndexByte(host, '@'); j >= 0 {
		host = host[j+1:]
	}
	if j := strings.IndexByte(host, ':'); j >= 0 {
		host = host[:j]
	}
	host = strings.ToLower(host)
	if host == "" || host == "localhost" || strings.ContainsAny(host, "*${}") {
		return ""
	}
	label, _, _ := strings.Cut(host, ".")
	if label == "" || strings.Trim(label, "0123456789") == "" { // an IP address
		return ""
	}
	return label
}

// servesHost reports whether a provider belongs to the service a host
// names: by the service's own name, or its repository's, ignoring a
// -service or -svc suffix on either side.
func servesHost(p End, host string) bool {
	base := func(s string) string {
		s = strings.ToLower(s)
		for _, suf := range []string{"-service", "-svc", "_service"} {
			s = strings.TrimSuffix(s, suf)
		}
		return s
	}
	h := base(host)
	return (p.Service != "" && base(p.Service) == h) || (p.Repo != "" && base(p.Repo) == h)
}

// names reports whether a symbol is the target or a member of it: the
// workflow function itself, the run method of a workflow class, a method
// of a stub's interface.
func names(symbol, target string) bool {
	return symbol != "" && (symbol == target || strings.HasPrefix(symbol, target+"."))
}

// routed describes the binding routing what u publishes to what p
// consumes, or returns "" when there is none: a RabbitMQ binding of u's
// exchange whose key pattern matches u's routing key, to p's queue; a
// Pub/Sub subscription p of u's topic.
func routed(u, p End, binds []End) string {
	for _, b := range binds {
		if b.Kind != u.Kind || b.Detail != p.Name || b.Repo != p.Repo {
			continue
		}
		switch u.Kind {
		case store.ContractAMQP:
			ue, uk, _ := strings.Cut(u.Name, "/")
			be, bk, _ := strings.Cut(b.Name, "/")
			if strings.Contains(u.Name, "/") && ue == be && amqpKeyMatch(bk, uk) {
				return fmt.Sprintf("exchange %s, key %q bound to queue %s by %s", be, bk, b.Detail, b.Symbol)
			}
		case store.ContractPubSub:
			if b.Name == u.Name {
				return fmt.Sprintf("subscription %s of topic %s, created by %s", b.Detail, b.Name, b.Symbol)
			}
		}
	}
	return ""
}

// amqpKeyMatch reports whether a binding's key pattern routes a message's
// routing key: words separated by dots, "*" for exactly one word, "#" for
// zero or more. An empty pattern stands for a fanout exchange's binding,
// which receives every message.
func amqpKeyMatch(pattern, key string) bool {
	if pattern == "" || pattern == "#" {
		return true
	}
	var match func(p, k []string) bool
	match = func(p, k []string) bool {
		switch {
		case len(p) == 0:
			return len(k) == 0
		case p[0] == "#":
			for i := 0; i <= len(k); i++ {
				if match(p[1:], k[i:]) {
					return true
				}
			}
			return false
		case len(k) == 0:
			return false
		case p[0] == "*" || p[0] == k[0]:
			return match(p[1:], k[1:])
		}
		return false
	}
	return match(strings.Split(pattern, "."), strings.Split(key, "."))
}
