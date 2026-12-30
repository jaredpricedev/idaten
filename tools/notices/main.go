// Command notices writes web/public/third-party-notices.txt: every third-party thing in the shipped product, with its
// licence text. Run it from the repository root, after "npm ci" in web:
//
//	go run ./tools/notices          write the file
//	go run ./tools/notices -check   fail when a dependency changed and the file was not written again
//
// npm packages are the production entries of web/package-lock.json, which is a few more than the build keeps.
// Check mode needs no node_modules; where they are present it also compares the licence texts.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const (
	output = "web/public/third-party-notices.txt"
	texts  = "tools/notices/texts"
	begin  = "== Components ==\n"
	end    = "== End of components ==\n"
)

// allowed lists the licences a shipped npm package or Go module may declare. Anything else stops the run, so that a
// person decides before it ships. docs/PROVENANCE.md says how.
var allowed = map[string]bool{"MIT": true, "ISC": true, "0BSD": true, "BSD-2-Clause": true, "BSD-3-Clause": true,
	"Apache-2.0": true, "OFL-1.1": true, "Unlicense": true, "PSF-2.0": true, "(MPL-2.0 OR Apache-2.0)": true}

type component struct {
	name, version, licence, note string
	files                        []string // licence and notice files, relative to the root
}

var licenceFile = regexp.MustCompile(`(?i)^(licen[cs]e|copying|notice|patents|ofl)`)

func main() {
	check := flag.Bool("check", false, "fail instead of writing")
	modules := flag.String("node-modules", "web/node_modules", "where the npm packages are installed")
	flag.Parse()
	if err := run(".", *modules, *check); err != nil {
		fmt.Fprintln(os.Stderr, "notices:", err)
		os.Exit(1)
	}
}

func run(root, nodeModules string, check bool) error {
	if !filepath.IsAbs(nodeModules) {
		nodeModules = filepath.Join(root, nodeModules)
	}
	npm, dev, err := lockfile(root)
	if err != nil {
		return err
	}
	goMods, err := vendored(root)
	if err != nil {
		return err
	}
	fips, err := fipsModule(root)
	if err != nil {
		return err
	}
	extra := []component{
		{name: "Go standard library and runtime", version: "as built", licence: "BSD-3-Clause", files: []string{texts + "/go-LICENSE", texts + "/go-PATENTS"},
			note: "Includes the golang.org/x packages that the standard library carries."},
		{name: "Go Cryptographic Module (FIPS 140-3)", version: fips, licence: "BSD-3-Clause", note: "Part of Go. See the Go standard library for the licence text."},
		{name: "IANA time zone database", version: "as built", licence: "public domain", note: "Embedded through the Go package time/tzdata."},
		{name: "Unicode CLDR and emoji data", version: "through emojibase-data", licence: "Unicode-3.0", files: []string{texts + "/unicode-LICENSE"},
			note: "Emoji names and search words."},
		{name: "iamcal/emoji-data shortcodes", version: "through emojibase-data", licence: "MIT", files: []string{texts + "/emoji-data-LICENSE"}},
		{name: "gemoji shortcodes", version: "through emojibase-data", licence: "MIT", files: []string{texts + "/gemoji-LICENSE"}},
		{name: "Vite preload helper", version: dev["vite"], licence: "MIT", files: []string{texts + "/vite-LICENSE"}, note: "Small helpers that the build adds to the interface."},
		{name: "Rolldown runtime", version: dev["rolldown"], licence: "MIT", files: []string{texts + "/rolldown-LICENSE"}, note: "Small helpers that the build adds to the interface."},
	}
	list := slices.Concat(goMods, npm, extra)
	slices.SortFunc(list, func(a, b component) int {
		if c := strings.Compare(a.name, b.name); c != 0 {
			return c
		}
		return strings.Compare(a.version, b.version)
	})
	var inventory strings.Builder
	inventory.WriteString(begin)
	for _, c := range list {
		fmt.Fprintf(&inventory, "%s | %s | %s\n", c.name, c.version, c.licence)
	}
	inventory.WriteString(end)

	old, readErr := os.ReadFile(filepath.Join(root, output))
	stale := errors.New(output + " is out of date: run \"npm ci\" in web, then \"go run ./tools/notices\", and commit the result")
	if check {
		if readErr != nil || !strings.Contains(string(old), inventory.String()) {
			return stale
		}
		if _, err := os.Stat(nodeModules); errors.Is(err, fs.ErrNotExist) {
			fmt.Println("notices: the component list matches; licence texts not compared (no node_modules)")
			return nil
		}
	}
	full, err := render(root, nodeModules, inventory.String(), list)
	if err != nil {
		return err
	}
	if check {
		if string(old) != full {
			return stale
		}
		return nil
	}
	return os.WriteFile(filepath.Join(root, output), []byte(full), 0o644)
}

func render(root, nodeModules, inventory string, list []component) (string, error) {
	var b strings.Builder
	b.WriteString(`Third-party notices for Idaten

Idaten includes the components below. Each belongs to its authors and is used under the licence shown; the licence
texts follow the list. The list of npm packages may name a few that the build leaves out.

Where a package offers "MPL-2.0 OR Apache-2.0" (DOMPurify), Idaten uses it under Apache-2.0.
DOMPurify (c) Cure53 and other contributors.

The container image also holds files from its base image (Red Hat Universal Base Image by default) and a certificate
bundle. Those are under their own licences and are not listed here. An image scan (SBOM) lists them.

Product and company names are trademarks of their owners. Idaten is not affiliated with, endorsed by or sponsored by
any of them.

`)
	b.WriteString(inventory)
	for _, c := range list {
		fmt.Fprintf(&b, "\n\n%s\n%s %s (%s)\n%s\n", strings.Repeat("=", 100), c.name, c.version, c.licence, strings.Repeat("=", 100))
		if c.note == "" && c.licence == "Unlicense" {
			c.note = "The package declares the Unlicense in package.json and ships no licence file."
		}
		if c.note != "" {
			b.WriteString(c.note + "\n")
		}
		files := c.files
		if len(files) == 1 && strings.HasPrefix(files[0], "node_modules/") {
			found, err := npmFiles(nodeModules, files[0], c)
			if err != nil {
				return "", err
			}
			files = found
		}
		for _, f := range files {
			path := filepath.Join(root, f)
			if rest, ok := strings.CutPrefix(f, "node_modules/"); ok {
				path = filepath.Join(nodeModules, rest)
			}
			text, err := os.ReadFile(path)
			if err != nil {
				return "", fmt.Errorf("%s %s: %w", c.name, c.version, err)
			}
			fmt.Fprintf(&b, "\n--- %s ---\n\n%s\n", filepath.Base(f), strings.TrimSpace(strings.ReplaceAll(string(text), "\r\n", "\n")))
		}
	}
	return b.String(), nil
}

// npmFiles lists the licence files of an installed package, and stops when the installed version is another one.
func npmFiles(nodeModules, pkg string, c component) ([]string, error) {
	dir := filepath.Join(nodeModules, strings.TrimPrefix(pkg, "node_modules/"))
	raw, err := os.ReadFile(filepath.Join(dir, "package.json"))
	if err != nil {
		return nil, fmt.Errorf("%s is not installed; run \"npm ci\" in web: %w", c.name, err)
	}
	var p struct{ Version string }
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	if p.Version != c.version {
		return nil, fmt.Errorf("%s: installed %s, lock file says %s; run \"npm ci\" in web", c.name, p.Version, c.version)
	}
	found, err := licenceFiles(dir, false)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, f := range found {
		if c.name == "dompurify" && f == "LICENSE-MPL" { // used under Apache-2.0
			continue
		}
		out = append(out, pkg+"/"+f)
	}
	if len(out) == 0 && c.licence != "Unlicense" {
		return nil, fmt.Errorf("%s %s has no licence file", c.name, c.version)
	}
	return out, nil
}

// lockfile returns the npm packages that can reach the build, and the versions of the development packages.
func lockfile(root string) (shipped []component, dev map[string]string, err error) {
	raw, err := os.ReadFile(filepath.Join(root, "web/package-lock.json"))
	if err != nil {
		return nil, nil, err
	}
	var lock struct {
		Packages map[string]struct {
			Version, License string
			Dev              bool
		}
	}
	if err := json.Unmarshal(raw, &lock); err != nil {
		return nil, nil, fmt.Errorf("web/package-lock.json: %w", err)
	}
	dev, seen := map[string]string{}, map[string]bool{}
	for path, p := range lock.Packages {
		i := strings.LastIndex(path, "node_modules/")
		if i < 0 {
			continue
		}
		name := path[i+len("node_modules/"):]
		if p.Dev {
			if path == "node_modules/"+name {
				dev[name] = p.Version
			}
			continue
		}
		if strings.HasPrefix(name, "@types/") || seen[name+"@"+p.Version] { // type declarations are never in a build
			continue
		}
		seen[name+"@"+p.Version] = true
		if !allowed[p.License] {
			return nil, nil, fmt.Errorf("%s %s declares the licence %q, which is not on the list; see docs/PROVENANCE.md", name, p.Version, p.License)
		}
		c := component{name: name, version: p.Version, licence: p.License}
		c.files = []string{path} // the package directory; render lists its licence files
		shipped = append(shipped, c)
	}
	return shipped, dev, nil
}

func licenceFiles(dir string, deep bool) ([]string, error) {
	var out []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != dir && !deep {
				return filepath.SkipDir
			}
			return nil
		}
		if licenceFile.MatchString(d.Name()) && filepath.Ext(path) != ".go" {
			rel, err := filepath.Rel(dir, path)
			if err != nil {
				return err
			}
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	return out, err
}

// vendored returns the Go modules that have packages in vendor/.
func vendored(root string) ([]component, error) {
	raw, err := os.ReadFile(filepath.Join(root, "vendor/modules.txt"))
	if err != nil {
		return nil, err
	}
	var out []component
	var mod, version string
	for _, line := range strings.Split(string(raw), "\n") {
		if f := strings.Fields(line); len(f) >= 3 && f[0] == "#" {
			mod, version = f[1], f[2]
		} else if mod != "" && line != "" && !strings.HasPrefix(line, "#") {
			dir := filepath.Join(root, "vendor", mod)
			files, err := licenceFiles(dir, true)
			if err != nil {
				return nil, err
			}
			c := component{name: mod, version: version}
			for _, f := range files {
				c.files = append(c.files, "vendor/"+mod+"/"+f)
				if text, err := os.ReadFile(filepath.Join(dir, f)); err != nil {
					return nil, err
				} else if c.licence == "" {
					c.licence = classify(string(text))
				}
			}
			if !allowed[c.licence] {
				return nil, fmt.Errorf("Go module %s %s has no licence file that this tool recognises; see docs/PROVENANCE.md", mod, version)
			}
			out = append(out, c)
			mod = ""
		}
	}
	return out, nil
}

// classify names the permissive licences by their opening grant. Anything else returns "".
func classify(text string) string {
	t := strings.Join(strings.Fields(text), " ")
	switch {
	case strings.Contains(t, "GNU ") || strings.Contains(t, "Mozilla Public License"):
		return ""
	case strings.Contains(t, "Permission to use, copy, modify, and distribute") || strings.Contains(t, "Permission to use, copy, modify, and/or distribute"):
		return "ISC"
	case strings.Contains(t, "Permission is hereby granted, free of charge"):
		return "MIT"
	case strings.Contains(t, "Redistribution and use in source and binary forms"):
		if strings.Contains(t, "Neither the name") {
			return "BSD-3-Clause"
		}
		return "BSD-2-Clause"
	}
	return ""
}

var fipsArg = regexp.MustCompile(`GOFIPS140=(v[0-9.]+)`)

func fipsModule(root string) (string, error) {
	raw, err := os.ReadFile(filepath.Join(root, "Dockerfile"))
	if err != nil {
		return "", err
	}
	m := fipsArg.FindSubmatch(raw)
	if m == nil {
		return "", errors.New("the Dockerfile no longer names a GOFIPS140 version")
	}
	return string(m[1]), nil
}
