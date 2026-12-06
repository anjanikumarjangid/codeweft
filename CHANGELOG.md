# Changelog

All notable changes are listed here. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions follow [Semantic Versioning](https://semver.org/).

## [0.9.3] - 2026-12-06

Watching keeps catching up after a failed re-index, and opening an index no longer writes to it.

### Fixed

- **Watch could stop catching up**: a re-index that failed, for example because another process was writing to the index at that moment, was not tried again until another file changed, so `codeweft serve` and `codeweft watch` could keep serving an index missing recent edits. It is now tried again on the next check.
- **Opening an index wrote to it**: every open, even only to read, took SQLite's write lock to record the schema version, so `codeweft query` or a second server opening the index during a re-index could make one of them fail with `database is locked`. An index already at the current version is opened without writing.

## [0.9.2] - 2026-12-06

Linux arm64 built and tested on native arm64 runners.

### Changed

- **Native arm64 builds**: the Linux arm64 release binary and the arm64 container image are built on GitHub's arm64 runners instead of with a cross compiler, and tested there: the binary is smoke-tested like the amd64 one, the image runs on pull requests, and CI runs the test suite on arm64.

## [0.9.1] - 2026-12-06

Java accuracy on large Spring services: inherited methods, more of Lombok and table links through repository bases. Indexes built by 0.9.0 are rebuilt once on first use.

### Added

- **More of Lombok**: `@SuperBuilder` (the builder chain keeps the subclass through the superclass's builder methods), `@Builder` on constructors and static methods, its `builderClassName`, `builderMethodName`, `buildMethodName`, `setterPrefix` and `toBuilder` options and `@Singular`, and the `log` field of `@Slf4j`, `@Log4j2` and the other logging annotations, so `log.info(...)` is a call into the logging library.
- **Table links through a repository base**: a repository extending a generic base interface of the repository's own (`BaseRepository<Order>`) is linked to its entity's table; queries held in constants of other classes are read for their tables; a method whose name only tells by a later word (`criteriaSearch`) is marked as a read or a write.
- **npm releases wait for npm**: `codeweft` is published only once every platform package downloads, and the release job ends once `codeweft` itself does, so `npx codeweft` never resolves a version whose binary is missing.

### Changed

- External Java calls are named after the library type declaring the method, as javac does, where that type is the same in every version of the library: `CrudRepository.save` instead of `JpaRepository.save`, `Collection.stream` instead of `List.stream`, `Iterable.forEach`.

### Fixed

- A Java call of a method inherited from a superclass of the repository, on a value of a declared type (`shipment.getCreatedBy()`, the getter of a base class), was matched by method name only, or missed; it is resolved through the class hierarchy, generic superclasses included. On Guava recall goes from 97.07% to 97.36% at the same precision.
- A method of a builder class is no longer matched by name alone: builders share their field names, so the guess often named another class's builder.
- A query parameter named `:from` (`BETWEEN :from AND :to`) was read as a `FROM` clause, linking a table called `and`.
- `@Document("receipts")` and Spring Data JDBC's `@Table("orders")`, with the name written without `collection =` or `value =`, were ignored or named after the class.
- A constant holding SQL with `*` (`SELECT * FROM ...`, `COUNT(*)`) was not recorded, so queries and routes naming it from other classes were not read; a concatenated query was marked inexact for the same reason.

## [0.9.0] - 2026-12-05

Java and Spring: calls through interfaces, Lombok, generics and method references resolve; database tables, routes built from constants and service names link services together. Indexes built by 0.8 are rebuilt once on first use.

### Added

- **Calls through interfaces**: the callers of a method, its callers graph and `find_tests` include calls naming an interface or superclass method it implements or overrides (in Go, an interface its method set satisfies), as with a Spring service injected by its interface. They are marked as such, and tests reached only that way are listed after the others.
- **Database tables** in `get_service_links` (kind `table`): JPA entities, Spring Data JDBC tables and MongoDB collections, linked to their Spring Data repositories, `@Query` methods (JPQL and native SQL) and every method calling those repositories, each marked as a read or a write.
- **Spring routes as clients reach them**: paths held in constants of other classes (`ApiPaths.ITEMS`, static imports, constants inherited from an interface), under the service's `server.servlet.context-path`, `spring.mvc.servlet.path` or `spring.webflux.base-path`. Constants of other classes also resolve in Kafka topics and other Java contracts.
- **Service-aware HTTP links**: a call naming its service (`http://catalog/...`, `@FeignClient(name = "catalog")`, a base URL from configuration) links only to the routes of the service of that name (`spring.application.name`, or the repository in a workspace) when one is indexed.
- **Lombok**: the members it generates (accessors from `@Getter`, `@Setter`, `@Data`, `@Value`, withers, the constructor annotations, `@Builder`'s builder) are indexed, so calls of them resolve and chains type through them.
- **Java method references and anonymous classes**: `Type::method`, `this::method` and `Type::new` are calls, and calls inside an anonymous class belong to the method creating it, like a lambda's. On Guava this raises recall from 93.26% to 96.84% at the same precision (99.45%), measured with a `javac` reference that counts them the same way.
- **Accuracy on Spring with Lombok**: the `javac` reference in `scripts/accuracy` runs annotation processors when given their options, leaving out calls made inside Lombok's generated members. On spring-boot-realworld-example-app, precision is 97.50% and recall 95.13%; the README lists what differs.
- **Java generics**: values taken out of an `Optional<User>`, a `List<Node>`, a `Map<K, V>`, a `Stream` or a `Mono`, and the parameters of lambdas passed to `forEach`, `map`, `filter` or `ifPresent` on them, have the type argument's type, as do the results of the repository's own generic classes (`CursorPager<ArticleData>.getData()`). On spring-boot-realworld-example-app recall goes from 95.13% to 100% and precision from 97.50% to 97.62%; on Guava recall goes from 96.84% to 97.07% at the same precision. Indexes are rebuilt once, as the stored results carry type arguments now.

### Fixed

- A Spring mapping's path was its first string anywhere in the annotation, so `@GetMapping(value = PATH, produces = "application/json")` was a route `application/json`. Only `value` or `path` is read now.
- A Java call of a method inherited from outside the repository (`repository.save(...)` on a Spring Data repository) is recorded as a call of that method (`JpaRepository.save`) instead of being dropped or matched by name.
- Symbols sharing a file, line and name (Lombok's constructors of one class) are listed in the same order on PostgreSQL as on SQLite.

## [0.8.2] - 2026-11-20

### Fixed

- **npm**: the `codeweft` package of 0.8.1 was built without its launcher (`bin/codeweft.js`), which an ignore rule had kept out of the repository, so `npx codeweft` had nothing to run. The launcher is in the repository now, the publish script refuses a package missing a file it lists, and CI checks the launcher is packed.

## [0.8.1] - 2026-11-20

### Fixed

- **npm on Windows**: npm refused the name of the Windows package, so 0.8.0 was not published to npm for any platform. The per-platform packages are now published under the `@codeweft` scope (`@codeweft/linux-x64`, `@codeweft/win32-x64`, ...); `npx codeweft` is unchanged.
- Releases on npm retry a failed publish and skip packages already published, so a re-run finishes a partial release; the *npm publish* workflow republishes an existing release by hand.

## [0.8.0] - 2026-11-20

The first release. codeweft was developed as *codewiki* until this release.

### Added

- **Indexing** of Go (`go/ast`), Java, Python and Protocol Buffers (tree-sitter): symbols, imports, call sites, routes and service contracts, in a local SQLite + FTS5 index. Go files are those of one build configuration (`--platform`).
- **TypeScript and JavaScript**: modules, functions, classes, interfaces, imports and `require`, the call graph and type hierarchy, Express and NestJS routes, `fetch` and axios calls, kafkajs, amqplib, SQS and Pub/Sub links, and `it`/`test` tests.
- **Call graph** resolved from declarations without a type checker: expression typing for Go, Java and Python, method sets, overloads by arity; each edge marked `exact` or `name`. Measured against `go/types`, javac and jedi (see the README's Accuracy section).
- **Type hierarchy**: Go method sets, Java and Python declared supertypes, interface method implementations.
- **Tests**: which tests reach a function, through the code and test helpers.
- **MCP tools** over stdio: `search_code`, `get_symbol`, `get_dependency_graph`, `get_implementations`, `find_tests`, `get_file_summary`, `get_architecture_overview`, `list_apis`, `get_service_links`. Every answer is capped and says what it left out.
- **Service links** (`get_service_links`, `codeweft links`): HTTP routes and the client calls reaching them; gRPC methods and their callers, named from `.proto` files; Kafka topics, from producers to consumers; Temporal workflows and activities, with task queues. Across Go, Java and Python.
- **RabbitMQ, SQS and Pub/Sub links**: producers to consumers in Go, Java and Python, through RabbitMQ bindings (with topic patterns) and Pub/Sub subscriptions declared in code.
- **Configuration values**: topics, URLs, routes and queues set in Spring `application*.yml`/`.properties` files, `.env` files or environment variables (`os.Getenv`, `os.getenv`, `System.getenv`) are resolved, so services configured with the same value link. Secret-looking keys are never read.
- **Workspaces**: one server over several repositories (`serve --workspace`), with links across them.
- **Self-hosted server** (`codeweft server`): clones repositories (or a GitHub organization), keeps them indexed from GitHub push webhooks and periodic syncs, and serves them over MCP Streamable HTTP with bearer tokens; `/status`, `/metrics`, `/healthz`, `/readyz`.
- **PostgreSQL** as an optional index store for the server (`CODEWEFT_DATABASE_URL`): one schema per repository, created and migrated automatically; replicas share the indexes and take turns indexing. SQLite stays the default. The test suite runs against PostgreSQL with `CODEWEFT_TEST_POSTGRES`.
- A restarted server serves the indexes it already has right away, and skips re-indexing a commit it has already indexed.
- **Sign-in with GitHub** for the server (`CODEWEFT_GITHUB_CLIENT_ID`, `CODEWEFT_GITHUB_CLIENT_SECRET`, `CODEWEFT_PUBLIC_URL`): MCP clients sign people in through the MCP authorization flow (dynamic client registration, PKCE, a confirmation page), and each person sees only the repositories their GitHub account can read. GitHub tokens are also accepted as bearer tokens. No sessions are stored.
- **Incremental re-indexing**: only changed files are parsed; an edit that keeps a file's declarations only resolves that file's calls again (about half a second on the Go standard library, 1.3 s on Kubernetes).
- **Distribution**: release binaries for Linux, macOS and Windows; container image on ghcr.io; Docker Compose and Helm; `npx codeweft`; Homebrew.
- **Benchmarks** (`make bench`) on a pinned corpus, and accuracy tools in `scripts/accuracy`.

### Changed

- Licensed under the Apache License 2.0 (commits before the switch were MIT).

[0.9.3]: https://github.com/anjanikumarjangid/codeweft/releases/tag/v0.9.3
[0.9.2]: https://github.com/anjanikumarjangid/codeweft/releases/tag/v0.9.2
[0.9.1]: https://github.com/anjanikumarjangid/codeweft/releases/tag/v0.9.1
[0.9.0]: https://github.com/anjanikumarjangid/codeweft/releases/tag/v0.9.0
[0.8.2]: https://github.com/anjanikumarjangid/codeweft/releases/tag/v0.8.2
[0.8.1]: https://github.com/anjanikumarjangid/codeweft/releases/tag/v0.8.1
[0.8.0]: https://github.com/anjanikumarjangid/codeweft/releases/tag/v0.8.0
