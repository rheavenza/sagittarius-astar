package tools

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/clitorhea/sagittarius-astar.git/internal/workspace"
)

const (
	maxFindResults   = 200
	maxSearchMatches = 50
	maxListedFiles   = 100_000
	searchTimeout    = 20 * time.Second
)

// listProjectFiles lists files under root (see workspace.ListFiles).
func listProjectFiles(root string) ([]string, bool, error) {
	return workspace.ListFiles(root, maxListedFiles)
}

// globToRegexp converts a glob with `**`, `*`, `?`, `[...]` and `{a,b}`
// support into an anchored regexp over slash-separated paths.
func globToRegexp(pattern string) (*regexp.Regexp, error) {
	var b strings.Builder
	b.WriteString("^")
	braces := 0
	for i := 0; i < len(pattern); i++ {
		c := pattern[i]
		switch c {
		case '*':
			if i+1 < len(pattern) && pattern[i+1] == '*' {
				if i+2 < len(pattern) && pattern[i+2] == '/' {
					b.WriteString("(?:.*/)?") // "**/" = zero or more directories
					i += 2
				} else {
					b.WriteString(".*")
					i++
				}
			} else {
				b.WriteString("[^/]*")
			}
		case '?':
			b.WriteString("[^/]")
		case '{':
			braces++
			b.WriteString("(?:")
		case '}':
			if braces > 0 {
				braces--
				b.WriteString(")")
			} else {
				b.WriteString(`\}`)
			}
		case ',':
			if braces > 0 {
				b.WriteString("|")
			} else {
				b.WriteString(",")
			}
		case '[':
			if j := strings.IndexByte(pattern[i:], ']'); j > 1 {
				class := pattern[i+1 : i+j]
				if strings.HasPrefix(class, "!") {
					class = "^" + class[1:]
				}
				b.WriteString("[" + class + "]")
				i += j
			} else {
				b.WriteString(`\[`)
			}
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	if braces > 0 {
		return nil, fmt.Errorf("unbalanced '{' in glob %q", pattern)
	}
	b.WriteString("$")
	return regexp.Compile(b.String())
}

// globMatcher returns a predicate over slash-separated relative paths. A
// pattern without "/" matches the file's base name anywhere in the tree
// (so "*.go" finds every Go file), like .gitignore semantics.
func globMatcher(pattern string) (func(string) bool, error) {
	re, err := globToRegexp(pattern)
	if err != nil {
		return nil, err
	}
	if !strings.Contains(pattern, "/") {
		return func(p string) bool { return re.MatchString(pathBase(p)) }, nil
	}
	return re.MatchString, nil
}

func pathBase(p string) string {
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		return p[i+1:]
	}
	return p
}

// findFiles implements the find_files tool.
func findFiles(pattern, dir string) (string, error) {
	match, err := globMatcher(pattern)
	if err != nil {
		return "", fmt.Errorf("find_files: %w", err)
	}
	files, truncatedList, err := listProjectFiles(dir)
	if err != nil {
		return "", fmt.Errorf("find_files: %w", err)
	}
	var hits []string
	for _, f := range files {
		if match(f) {
			hits = append(hits, f)
		}
	}
	if len(hits) == 0 {
		return fmt.Sprintf("No files matching %q under %s", pattern, dir), nil
	}
	total := len(hits)
	if total > maxFindResults {
		hits = hits[:maxFindResults]
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d file(s) matching %q under %s", total, pattern, dir)
	if total > maxFindResults {
		fmt.Fprintf(&b, " (showing first %d — narrow the pattern)", maxFindResults)
	}
	if truncatedList {
		b.WriteString(" (file listing truncated)")
	}
	b.WriteString(":\n")
	for _, h := range hits {
		b.WriteString(joinDisplay(dir, h) + "\n")
	}
	return strings.TrimRight(b.String(), "\n"), nil
}

// joinDisplay renders a listed path relative to the cwd when dir is ".".
func joinDisplay(dir, rel string) string {
	if dir == "." || dir == "" {
		return rel
	}
	return filepath.ToSlash(filepath.Join(dir, rel))
}

// searchOpts are search_regex's optional arguments.
type searchOpts struct {
	fileGlob        string
	caseInsensitive bool
	mode            string // "content" (default) or "files"
	context         int    // lines of context around each shown match
	maxOutput       int    // bytes of rendered content; 0 = maxSearchOutput
}

// hit is one matching line.
type hit struct {
	path string // display path
	line int
	text string
}

const (
	// maxSearchCollect bounds how many matches are counted.
	maxSearchCollect = 2000
	// maxMatchesPerFile are shown per file in content mode.
	maxMatchesPerFile = 8
	// maxSearchContext caps the context option.
	maxSearchContext = 5
	// maxSearchOutput bounds the rendered result.
	maxSearchOutput = 12 * 1024
)

// searchFiles implements search_regex: ripgrep when available (fast,
// .gitignore-aware, skips binaries), otherwise a Go fallback over
// listProjectFiles. Matches are grouped by file.
func searchFiles(ctx context.Context, pattern, dir string, o searchOpts) (string, error) {
	if o.caseInsensitive && !strings.HasPrefix(pattern, "(?i)") {
		pattern = "(?i)" + pattern
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return "", fmt.Errorf("search_regex: invalid pattern %q: %w", pattern, err)
	}
	switch o.mode {
	case "", "content":
		o.mode = "content"
	case "files", "files_with_matches", "count":
		o.mode = "files"
	default:
		return "", fmt.Errorf("search_regex: output_mode must be \"content\" or \"files\", not %q", o.mode)
	}
	o.context = max(0, min(o.context, maxSearchContext))
	if o.maxOutput <= 0 {
		o.maxOutput = limitsFrom(ctx).SearchBytes
	}

	var hits []hit
	capped := false
	if rg, err := exec.LookPath("rg"); err == nil {
		hits, capped, err = ripgrep(ctx, rg, pattern, dir, o.fileGlob)
		if err != nil {
			return "", err
		}
	} else {
		hits, capped, err = goSearch(re, dir, o.fileGlob)
		if err != nil {
			return "", err
		}
	}
	if len(hits) == 0 {
		return fmt.Sprintf("No matches found for pattern %q in %s", pattern, dir), nil
	}
	if o.mode == "files" {
		return renderSearchFiles(hits, capped), nil
	}
	return renderSearchContent(hits, capped, dir, o.context, o.maxOutput), nil
}

// groupHits groups hits by path, keeping the order files were found in.
func groupHits(hits []hit) (order []string, by map[string][]hit) {
	by = map[string][]hit{}
	for _, h := range hits {
		if _, ok := by[h.path]; !ok {
			order = append(order, h.path)
		}
		by[h.path] = append(by[h.path], h)
	}
	return order, by
}

func countNote(hits []hit, files int, capped bool) string {
	total := fmt.Sprintf("%d matches in %d files", len(hits), files)
	if capped {
		total = fmt.Sprintf("at least %d matches in %d+ files (stopped counting)", len(hits), files)
	}
	return total
}

func renderSearchFiles(hits []hit, capped bool) string {
	order, by := groupHits(hits)
	var b strings.Builder
	shown := 0
	for _, p := range order {
		if shown == maxFindResults {
			break
		}
		fmt.Fprintf(&b, "%s (%d)\n", p, len(by[p]))
		shown++
	}
	note := countNote(hits, len(order), capped)
	if shown < len(order) {
		note += fmt.Sprintf("; first %d files listed", shown)
	}
	b.WriteString("(" + note + ")")
	return b.String()
}

func renderSearchContent(hits []hit, capped bool, dir string, context, maxOutput int) string {
	order, by := groupHits(hits)
	var b strings.Builder
	shown := 0
	for _, p := range order {
		if shown >= maxSearchMatches || b.Len() > maxOutput {
			break
		}
		fh := by[p]
		n := min(len(fh), maxMatchesPerFile, maxSearchMatches-shown)
		b.WriteString(p + "\n")
		if context > 0 {
			writeWithContext(&b, dir, p, fh[:n], context)
		} else {
			for _, h := range fh[:n] {
				fmt.Fprintf(&b, "%6d: %s\n", h.line, clipLine(strings.TrimSpace(h.text)))
			}
		}
		shown += n
		if more := len(fh) - n; more > 0 {
			fmt.Fprintf(&b, "       … %d more in this file\n", more)
		}
	}
	if shown < len(hits) || capped {
		fmt.Fprintf(&b, "(showing %d of %s; narrow the pattern, set dir or file_glob, or use output_mode=\"files\" to see where all matches are)",
			shown, countNote(hits, len(order), capped))
	}
	return strings.TrimRight(b.String(), "\n")
}

// writeWithContext prints matches with surrounding lines ("NN: " marks a
// match, "NN- " context); overlapping ranges merge, gaps print "--".
func writeWithContext(b *strings.Builder, dir, display string, fh []hit, context int) {
	data, err := os.ReadFile(resolveDisplay(dir, display))
	if err != nil {
		for _, h := range fh {
			fmt.Fprintf(b, "%6d: %s\n", h.line, clipLine(strings.TrimSpace(h.text)))
		}
		return
	}
	lines := strings.Split(string(data), "\n")
	isHit := map[int]bool{}
	for _, h := range fh {
		isHit[h.line] = true
	}
	last := 0
	for _, h := range fh {
		from, to := max(h.line-context, last+1, 1), min(h.line+context, len(lines))
		if last > 0 && from > last+1 {
			b.WriteString("    --\n")
		}
		for i := from; i <= to; i++ {
			sep := "-"
			if isHit[i] {
				sep = ":"
			}
			fmt.Fprintf(b, "%6d%s %s\n", i, sep, clipLine(strings.TrimRight(lines[i-1], " \t\r")))
		}
		last = max(last, to)
	}
}

// resolveDisplay maps a display path back to a file path.
func resolveDisplay(dir, display string) string {
	if filepath.IsAbs(display) || dir == "" || dir == "." {
		return filepath.FromSlash(display)
	}
	if strings.HasPrefix(display, filepath.ToSlash(filepath.Clean(dir))+"/") {
		return filepath.FromSlash(display)
	}
	return filepath.Join(dir, filepath.FromSlash(display))
}

func clipLine(s string) string {
	if len(s) > 300 {
		return TruncateUTF8(s, 300) + "…"
	}
	return s
}

func ripgrep(ctx context.Context, rg, pattern, dir, fileGlob string) ([]hit, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, searchTimeout)
	defer cancel()
	// --null ends the path with NUL, so Windows drive letters and colons in
	// names don't break parsing.
	args := []string{"--line-number", "--no-heading", "--null", "--color=never", "--max-columns=300", "--max-columns-preview"}
	if fileGlob != "" {
		args = append(args, "--glob", fileGlob)
	}
	// Skip the same dependency/build dirs as the Go fallback even when no
	// .gitignore lists them, unless the search starts inside one.
	inside := map[string]bool{}
	for _, part := range strings.Split(filepath.ToSlash(filepath.Clean(dir)), "/") {
		inside[part] = true
	}
	for _, name := range workspace.IgnoredDirNames() {
		if !inside[name] {
			args = append(args, "--glob", "!"+name+"/")
		}
	}
	args = append(args, "--regexp", pattern, "--", dir)
	cmd := exec.CommandContext(ctx, rg, args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false, err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return nil, false, err
	}

	var hits []hit
	capped := false
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		if len(hits) >= maxSearchCollect {
			capped = true
			cancel() // stop rg early
			break
		}
		if h, ok := parseRgLine(sc.Text()); ok {
			hits = append(hits, h)
		}
	}
	_ = cmd.Wait()
	// rg exits 1 for "no matches" and 2 for errors.
	if cmd.ProcessState != nil && cmd.ProcessState.ExitCode() == 2 && len(hits) == 0 {
		return nil, false, fmt.Errorf("search_regex: %s", strings.TrimSpace(stderr.String()))
	}
	return hits, capped, nil
}

// parseRgLine parses rg's "path\x00line:text".
func parseRgLine(s string) (hit, bool) {
	path, rest, ok := strings.Cut(s, "\x00")
	if !ok {
		return hit{}, false
	}
	num, text, ok := strings.Cut(rest, ":")
	if !ok {
		return hit{}, false
	}
	n, err := strconv.Atoi(num)
	if err != nil {
		return hit{}, false
	}
	return hit{path: strings.TrimPrefix(filepath.ToSlash(path), "./"), line: n, text: text}, true
}

func goSearch(re *regexp.Regexp, dir, fileGlob string) ([]hit, bool, error) {
	var match func(string) bool
	if fileGlob != "" {
		m, err := globMatcher(fileGlob)
		if err != nil {
			return nil, false, fmt.Errorf("search_regex: %w", err)
		}
		match = m
	}
	files, _, err := listProjectFiles(dir)
	if err != nil {
		return nil, false, fmt.Errorf("search_regex: %w", err)
	}

	var hits []hit
	for _, rel := range files {
		if match != nil && !match(rel) {
			continue
		}
		full := filepath.Join(dir, filepath.FromSlash(rel))
		info, err := os.Stat(full)
		if err != nil || info.Size() > maxSearchFileBytes {
			continue
		}
		data, err := os.ReadFile(full)
		if err != nil || looksBinary(data) {
			continue
		}
		for i, line := range strings.Split(string(data), "\n") {
			if !re.MatchString(line) {
				continue
			}
			if len(hits) >= maxSearchCollect {
				return hits, true, nil
			}
			hits = append(hits, hit{path: strings.TrimPrefix(joinDisplay(dir, rel), "./"), line: i + 1, text: strings.TrimRight(line, "\r")})
		}
	}
	return hits, false, nil
}
