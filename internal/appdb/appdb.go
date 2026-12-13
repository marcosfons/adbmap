package appdb

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/marcosfons/adbmap/internal/adb"
)

type File struct {
	Path     string // relative to the app's data folder
	Size     int64
	WAL      int64
	Modified time.Time
}

// run-as works only for debuggable apps; su only on emulator images without Play.
func Access(c adb.Client, pkg string, debuggable bool) string {
	if debuggable {
		if out, _ := c.Shell(10*time.Second, "run-as "+adb.Quote(pkg)+" true && echo ok"); strings.Contains(out, "ok") {
			return "run-as"
		}
	}
	if out, _ := c.Shell(10*time.Second, "su 0 true 2>/dev/null && echo ok"); strings.Contains(out, "ok") {
		return "su"
	}
	return ""
}

func wrap(how, pkg, script string) string {
	if how == "su" {
		return "su 0 sh -c " + adb.Quote("cd /data/data/"+pkg+" && "+script)
	}
	return "run-as " + adb.Quote(pkg) + " sh -c " + adb.Quote(script)
}

func List(c adb.Client, pkg, how string) ([]File, error) {
	script := `find . -type f \( -name '*.db' -o -name '*.sqlite' -o -name '*.sqlite3' -o -name '*-wal' -o -path './databases/*' \) -exec stat -c '%s|%Y|%n' {} + 2>/dev/null`
	out, err := c.Shell(30*time.Second, wrap(how, pkg, script))
	if err != nil && out == "" {
		return nil, err
	}
	sizes := map[string]File{}
	wal := map[string]int64{}
	for _, line := range strings.Split(out, "\n") {
		p := strings.SplitN(strings.TrimSpace(line), "|", 3)
		if len(p) != 3 {
			continue
		}
		size, _ := strconv.ParseInt(p[0], 10, 64)
		mod, _ := strconv.ParseInt(p[1], 10, 64)
		name := strings.TrimPrefix(p[2], "./")
		switch {
		case strings.HasSuffix(name, "-wal"):
			wal[strings.TrimSuffix(name, "-wal")] = size
		case strings.HasSuffix(name, "-shm"), strings.HasSuffix(name, "-journal"):
		default:
			sizes[name] = File{Path: name, Size: size, Modified: time.Unix(mod, 0)}
		}
	}
	var fs []File
	for n, f := range sizes {
		f.WAL = wal[n]
		fs = append(fs, f)
	}
	sort.Slice(fs, func(i, j int) bool { return fs[i].Path < fs[j].Path })
	return fs, nil
}

func Pick(fs []File, name string) (*File, error) {
	var hits []File
	for _, f := range fs {
		if f.Path == name {
			return &f, nil
		}
		if strings.Contains(strings.ToLower(f.Path), strings.ToLower(name)) {
			hits = append(hits, f)
		}
	}
	switch len(hits) {
	case 1:
		return &hits[0], nil
	case 0:
		return nil, fmt.Errorf("no database matches %q", name)
	}
	var ps []string
	for _, h := range hits {
		ps = append(ps, h.Path)
	}
	return nil, fmt.Errorf("%d databases match %q; name one: %s", len(hits), name, strings.Join(ps, ", "))
}

// Recent writes live in the WAL until a checkpoint: the copy needs it to show them.
func Pull(c adb.Client, pkg, how string, f *File, dir string) (string, error) {
	os.MkdirAll(dir, 0o755)
	local := filepath.Join(dir, strings.ReplaceAll(f.Path, "/", "__"))
	for _, suf := range []string{"", "-wal", "-shm"} {
		os.Remove(local + suf)
		if suf != "" && f.WAL == 0 {
			continue
		}
		b, err := c.ExecOut(2*time.Minute, wrap(how, pkg, "cat "+adb.Quote(f.Path+suf)+" 2>/dev/null"))
		if err != nil {
			return "", err
		}
		if suf == "" && len(b) < 100 {
			return "", fmt.Errorf("could not read %s (%d bytes came back)", f.Path, len(b))
		}
		if len(b) > 0 {
			if err := os.WriteFile(local+suf, b, 0o600); err != nil {
				return "", err
			}
		}
	}
	if f.WAL > 0 {
		exec.Command(sqlite(), local, "PRAGMA wal_checkpoint(TRUNCATE);").Run()
	}
	return local, nil
}

func sqlite() string {
	if p, err := exec.LookPath("sqlite3"); err == nil {
		return p
	}
	return "sqlite3"
}

func run(db string, sql string) (string, error) {
	out, err := exec.Command(sqlite(), "-readonly", "-separator", "\t", db, sql).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("sqlite3: %s", strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

// runEach feeds statements on stdin, where sqlite3 goes on past a failing one: views and
// indexes can use collations only the app registers (PHONEBOOK, LOCALIZED).
func runEach(db string, stmts []string) string {
	cmd := exec.Command(sqlite(), "-readonly", "-separator", "\t", db)
	cmd.Stdin = strings.NewReader(strings.Join(stmts, "\n") + "\n")
	out, _ := cmd.Output()
	return string(out)
}

func lit(s string) string   { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
func ident(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }

func Describe(db string) (string, error) {
	names, err := run(db, `SELECT name, type FROM sqlite_schema WHERE type IN ('table','view') AND name NOT LIKE 'sqlite_%' ORDER BY name;`)
	if err != nil {
		return "", err
	}
	type tbl struct {
		kind string
		cols []string
	}
	tables := map[string]*tbl{}
	var order, colQ, countQ []string
	for _, line := range strings.Split(strings.TrimSpace(names), "\n") {
		n, kind, ok := strings.Cut(line, "\t")
		if !ok {
			continue
		}
		tables[n] = &tbl{kind: kind}
		order = append(order, n)
		colQ = append(colQ, fmt.Sprintf("SELECT %s, name, type, pk FROM pragma_table_info(%s);", lit(n), lit(n)))
		if kind == "table" {
			countQ = append(countQ, fmt.Sprintf("SELECT %s, count(*) FROM %s NOT INDEXED;", lit(n), ident(n)))
		}
	}
	for _, line := range strings.Split(strings.TrimSpace(runEach(db, colQ)), "\n") {
		p := strings.Split(line, "\t")
		if len(p) < 4 || tables[p[0]] == nil {
			continue
		}
		c := p[1]
		if p[2] != "" {
			c += " " + strings.ToLower(p[2])
		}
		if p[3] != "0" {
			c += " pk"
		}
		tables[p[0]].cols = append(tables[p[0]].cols, c)
	}
	counts := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(runEach(db, countQ)), "\n") {
		if k, v, ok := strings.Cut(line, "\t"); ok {
			counts[k] = v
		}
	}
	info, _ := run(db, "PRAGMA page_size; PRAGMA page_count; PRAGMA user_version; PRAGMA freelist_count; SELECT count(*) FROM sqlite_schema WHERE type='index';")
	iv := strings.Fields(info)
	var b strings.Builder
	if len(iv) == 5 {
		ps, _ := strconv.ParseInt(iv[0], 10, 64)
		pc, _ := strconv.ParseInt(iv[1], 10, 64)
		fl, _ := strconv.ParseInt(iv[3], 10, 64)
		fmt.Fprintf(&b, "%d tables and views, %s indexes, user_version %s, %d pages of %d B, %d free pages (%d%%)\n",
			len(order), iv[4], iv[2], pc, ps, fl, pct(fl, pc))
	}
	for _, n := range order {
		t := tables[n]
		rows := counts[n]
		if t.kind == "view" {
			rows = "view"
		}
		cols := strings.Join(t.cols, ", ")
		if cols == "" {
			cols = "columns unreadable here (a collation the app registers)"
		}
		fmt.Fprintf(&b, "%s (%s): %s\n", n, firstOr(rows, "?"), cols)
	}
	return b.String(), nil
}

func Query(db, sql string, max int) (string, int, error) {
	out, err := exec.Command(sqlite(), "-readonly", "-header", "-separator", " | ", db, sql).CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if strings.Contains(msg, "no such collation") {
			msg += " (the app registers it: read the table without that view or index, e.g. FROM t NOT INDEXED)"
		}
		return "", 0, fmt.Errorf("sqlite3: %s", msg)
	}
	lines := strings.Split(strings.TrimRight(string(out), "\n"), "\n")
	rows := len(lines) - 1
	if len(lines) > max+1 {
		lines = append(lines[:max+1], fmt.Sprintf("(%d more rows; add LIMIT/WHERE or -n)", rows-max))
	}
	return strings.Join(lines, "\n"), rows, nil
}

func firstOr(s, alt string) string {
	if s == "" {
		return alt
	}
	return s
}

func pct(a, b int64) int64 {
	if b == 0 {
		return 0
	}
	return 100 * a / b
}
