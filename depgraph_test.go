package domains_test

import (
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

type listedPkg struct {
	path, module string
	std          bool
}

func goOut(t *testing.T, args ...string) string {
	t.Helper()
	cmd := exec.Command("go", args...)
	cmd.Env = append(os.Environ(), "GOWORK=off", "CGO_ENABLED=0")
	out, err := cmd.Output()
	if err != nil {
		stderr := ""
		if ee, ok := err.(*exec.ExitError); ok {
			stderr = string(ee.Stderr)
		}
		t.Fatalf("go %s: %v\n%s", strings.Join(args, " "), err, stderr)
	}
	return string(out)
}

func deps(t *testing.T, withTests bool) []listedPkg {
	t.Helper()
	args := []string{"list", "-deps", "-f", "{{.ImportPath}}|{{.Standard}}|{{with .Module}}{{.Path}}{{end}}"}
	if withTests {
		args = append(args, "-test")
	}
	var pkgs []listedPkg
	for line := range strings.Lines(goOut(t, append(args, "./...")...)) {
		f := strings.Split(strings.TrimSpace(line), "|")
		if len(f) != 3 {
			continue
		}
		path, _, _ := strings.Cut(f[0], " ")
		pkgs = append(pkgs, listedPkg{path: path, std: f[1] == "true", module: f[2]})
	}
	if len(pkgs) == 0 {
		t.Fatal("go list -deps listed nothing")
	}
	return pkgs
}

// TestDomainsNeedsOnlyXNet: domains requires no Fletch module, and outside the
// standard library links only golang.org/x/net (idna and publicsuffix; its
// tests also use dns/dnsmessage) and the golang.org/x/text packages idna
// needs. The module graph of x/net itself is not checked.
func TestDomainsNeedsOnlyXNet(t *testing.T) {
	const self = "fletch.page/domains"
	allowed := []string{self, "golang.org/x/net", "golang.org/x/text"}
	for _, m := range strings.Fields(goOut(t, "list", "-m", "-f", "{{.Path}}", "all")) {
		if (m == "fletch.page" || strings.HasPrefix(m, "fletch.page/")) && m != self {
			t.Errorf("%s requires %s", self, m)
		}
	}
	for _, p := range deps(t, true) {
		if !p.std && !slices.Contains(allowed, p.module) {
			t.Errorf("%s depends on %s (module %q)", self, p.path, p.module)
		}
	}
	for _, p := range deps(t, false) {
		if p.module == "golang.org/x/net" && !slices.Contains([]string{"golang.org/x/net/idna", "golang.org/x/net/publicsuffix"}, p.path) {
			t.Errorf("%s links %s; only idna and publicsuffix are allowed outside tests", self, p.path)
		}
	}
}
