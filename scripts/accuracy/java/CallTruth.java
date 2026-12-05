import com.sun.source.tree.*;
import com.sun.source.util.*;
import javax.lang.model.element.*;
import javax.tools.*;
import java.nio.file.*;
import java.util.*;
import java.util.stream.*;

/**
 * Compiles a Java source tree with javac (as far as its dependencies allow:
 * missing annotation libraries do not stop method calls from resolving) and
 * prints every resolved call as "caller callee", in codeweft's naming:
 * package, classes, then the method, or the class name again for a
 * constructor. Calls inside an anonymous class belong to the method
 * creating it, as calls inside a lambda do, and so do method references
 * (Foo::bar, Foo::new), as in codeweft; creating an anonymous subclass of
 * a class calls that class's constructor.
 *
 * Usage: javac -d /tmp/ct CallTruth.java && java -cp /tmp/ct CallTruth SRC_DIR [JAVAC_OPTION...] > truth.txt
 *
 * Annotation processors are off unless options are given, which replace
 * -proc:none: for Lombok, "-processorpath lombok.jar -cp lombok.jar", with
 * lombok.addLombokGeneratedAnnotation = true in a lombok.config above the
 * sources. Calls to the members Lombok generates then resolve, and calls
 * made inside them (toString() calling the getters) are left out: no one
 * wrote them.
 */
public class CallTruth {
    static String qual(Element e) {
        Deque<String> parts = new ArrayDeque<>();
        Element x = e;
        while (x != null && !(x instanceof PackageElement)) {
            if (x instanceof TypeElement || x instanceof ExecutableElement) {
                String n = x.getSimpleName().toString();
                if (x.getKind() == ElementKind.CONSTRUCTOR) n = x.getEnclosingElement().getSimpleName().toString();
                if (n.isEmpty()) return null; // anonymous class
                parts.addFirst(n);
            }
            x = x.getEnclosingElement();
        }
        if (x == null) return null;
        String pkg = ((PackageElement) x).getQualifiedName().toString();
        return (pkg.isEmpty() ? "" : pkg + ".") + String.join(".", parts);
    }

    // generated reports whether Lombok wrote a member (it marks them with
    // @lombok.Generated when lombok.addLombokGeneratedAnnotation is set).
    static boolean generated(Element e) {
        for (var a : e.getAnnotationMirrors()) {
            if (a.getAnnotationType().toString().equals("lombok.Generated")) return true;
        }
        return false;
    }

    public static void main(String[] args) throws Exception {
        List<Path> files;
        try (Stream<Path> s = Files.walk(Path.of(args[0]))) {
            files = s.filter(p -> p.toString().endsWith(".java")).collect(Collectors.toList());
        }
        JavaCompiler jc = ToolProvider.getSystemJavaCompiler();
        StandardJavaFileManager fm = jc.getStandardFileManager(null, null, null);
        List<String> opts = new ArrayList<>(List.of("-Xmaxerrs", "100000"));
        if (args.length > 1) {
            opts.addAll(Arrays.asList(args).subList(1, args.length));
        } else {
            opts.add("-proc:none");
        }
        JavacTask task = (JavacTask) jc.getTask(null, fm, d -> {}, opts, null,
                fm.getJavaFileObjectsFromPaths(files));
        Iterable<? extends CompilationUnitTree> units = task.parse();
        task.analyze();
        Trees trees = Trees.instance(task);
        Set<String> edges = new TreeSet<>();
        for (CompilationUnitTree cu : units) {
            new TreePathScanner<Void, Void>() {
                // The method a call is in: through anonymous classes, the
                // method of a named class creating them.
                String caller() {
                    TreePath method = null;
                    for (TreePath p = getCurrentPath(); p != null; p = p.getParentPath()) {
                        Tree t = p.getLeaf();
                        if (t instanceof MethodTree) {
                            Element e = trees.getElement(p);
                            if (e != null && generated(e)) return null; // written by Lombok
                            method = p;
                        }
                        if (t instanceof ClassTree c) {
                            if (c.getSimpleName().toString().isEmpty()) { method = null; continue; }
                            if (method == null) return null;
                            Element e = trees.getElement(method);
                            return e == null ? null : qual(e);
                        }
                    }
                    return null;
                }
                void record(Element callee) {
                    if (!(callee instanceof ExecutableElement)) return;
                    String c = caller(), t = qual(callee);
                    if (c == null || t == null) return;
                    edges.add(c + " " + t);
                }
                @Override public Void visitMethodInvocation(MethodInvocationTree n, Void v) {
                    record(trees.getElement(new TreePath(getCurrentPath(), n.getMethodSelect())));
                    return super.visitMethodInvocation(n, v);
                }
                @Override public Void visitMemberReference(MemberReferenceTree n, Void v) {
                    record(trees.getElement(getCurrentPath()));
                    return super.visitMemberReference(n, v);
                }
                @Override public Void visitNewClass(NewClassTree n, Void v) {
                    Element ctor = trees.getElement(getCurrentPath());
                    if (n.getClassBody() != null && ctor != null) {
                        // new Base() { ... }: the anonymous class's constructor
                        // runs Base's; new Iface() { ... } calls nothing of Iface.
                        TypeElement anon = (TypeElement) ctor.getEnclosingElement();
                        Element sup = anon.getSuperclass() instanceof javax.lang.model.type.DeclaredType d ? d.asElement() : null;
                        if (sup != null && !sup.toString().equals("java.lang.Object")) {
                            for (Element m : sup.getEnclosedElements()) {
                                if (m.getKind() == ElementKind.CONSTRUCTOR) { record(m); break; }
                            }
                        }
                    } else {
                        record(ctor);
                    }
                    return super.visitNewClass(n, v);
                }
            }.scan(cu, null);
        }
        edges.forEach(System.out::println);
        System.err.println(files.size() + " files, " + edges.size() + " distinct call edges");
    }
}
