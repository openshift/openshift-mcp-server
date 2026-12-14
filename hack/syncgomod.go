// Command syncgomod resolves a conflicted go.mod. make reconcile-go-mod runs
// it before the generators, while go.mod is still unmerged, passing the
// downstream stage, the upstream stage, and an output path.
// Shared modules and the go directive move to the upstream version when that
// version is newer. A newer downstream version is an error. Upstream-only
// requirements are kept at the upstream version. Downstream-only requirements
// are added. go mod tidy may rewrite the result again.
package main

import (
	"errors"
	"fmt"
	"go/version"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/semver"
)

func main() {
	if len(os.Args) != 4 {
		fmt.Fprintln(os.Stderr, "usage: syncgomod down.mod up.mod out.mod")
		os.Exit(2)
	}
	ok := true
	sanitizedArgs := make([]string, 3)
	for i, f := range os.Args[1:] {
		if !filepath.IsLocal(f) {
			fmt.Fprintf(os.Stderr, "Parameters must be local/relative files; rejecting %s\n", f)
			ok = false
		}
		sanitizedArgs[i] = filepath.Clean(f)
	}
	if !ok {
		os.Exit(2)
	}
	out, err := resolve(sanitizedArgs[0], sanitizedArgs[1])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := os.WriteFile(sanitizedArgs[2], out, 0o644); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func resolve(downPath, upPath string) ([]byte, error) {
	// NOTE: We're only using the tip revisions of both branches, not the common ancestor. The only
	// currently known gap is if upstream legitimately deleted a dep it'll look the same as a
	// downstream-only entry. However, since it should end up unused downstream after merge,
	// `go mod tidy` should scrub it. (There's also the chance it will still be in use downstream
	// by downstream-only code, in which case it'll stick and that's fine.)
	down, err := parse(downPath)
	if err != nil {
		return nil, err
	}
	up, err := parse(upPath)
	if err != nil {
		return nil, err
	}
	if len(down.Replace)+len(up.Replace)+len(down.Exclude)+len(up.Exclude) > 0 {
		return nil, fmt.Errorf("go.mod has replace or exclude directives")
	}

	downGo, upGo := goVersion(down), goVersion(up)
	var blocked []string
	var scriptlet string
	if downGo != upGo {
		// go.mod stores "1.22.0"; go/version wants "go1.22.0".
		if !version.IsValid("go"+downGo) || !version.IsValid("go"+upGo) {
			return nil, fmt.Errorf("could not compare go directive (%s vs %s)", upGo, downGo)
		}
		if version.Compare("go"+upGo, "go"+downGo) < 0 {
			blocked = append(blocked, fmt.Sprintf("go directive downstream %s upstream %s", downGo, upGo))
		}
	}

	downReq := versions(down)
	upReq := versions(up)
	paths := make([]string, 0, len(downReq)+len(upReq))
	for path := range downReq {
		paths = append(paths, path)
	}
	for path := range upReq {
		if _, ok := downReq[path]; !ok {
			paths = append(paths, path)
		}
	}
	slices.Sort(paths)

	for _, path := range paths {
		downVer, inDown := downReq[path]
		upVer, inUp := upReq[path]
		switch {
		case inDown && inUp:
			if !semver.IsValid(downVer) || !semver.IsValid(upVer) {
				return nil, fmt.Errorf("could not compare %s (%s vs %s)", path, upVer, downVer)
			}
			switch semver.Compare(upVer, downVer) {
			case 1:
				if err := up.AddRequire(path, upVer); err != nil {
					return nil, err
				}
			case -1:
				blocked = append(blocked, fmt.Sprintf("%s downstream %s upstream %s", path, downVer, upVer))
				scriptlet += fmt.Sprintf("go mod edit -require %s@%s\n", path, downVer)
			}
		case inUp:
			// Already present on the upstream file, which is the base.
		default:
			if err := up.AddRequire(path, downVer); err != nil {
				return nil, err
			}
		}
	}
	if len(blocked) > 0 {
		msg := fmt.Sprintf("downstream go.mod is newer than upstream for: %s", strings.Join(blocked, "; "))
		if scriptlet != "" {
			msg += "\nYou may be able to resolve this by pushing the result of the following scriptlet upstream:\n\n" + scriptlet + "\ngo mod tidy\n"
		}
		return nil, errors.New(msg)
	}
	up.Cleanup()
	return up.Format()
}

func parse(path string) (*modfile.File, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return modfile.Parse(path, data, nil)
}

func versions(f *modfile.File) map[string]string {
	out := make(map[string]string, len(f.Require))
	for _, req := range f.Require {
		if req.Mod.Path != "" {
			out[req.Mod.Path] = req.Mod.Version
		}
	}
	return out
}

func goVersion(f *modfile.File) string {
	if f.Go == nil {
		return ""
	}
	return f.Go.Version
}
