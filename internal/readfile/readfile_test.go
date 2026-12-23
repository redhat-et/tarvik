package readfile

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

var nextOffset = regexp.MustCompile(`offset=(\d+)(?: and column=(\d+))?\]$`)

func writeTemp(t *testing.T, content string) (dir, path string) {
	t.Helper()
	dir = t.TempDir()
	path = filepath.Join(dir, "file.txt")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir, path
}

// readAll follows the paging footer the way an agent would.
func readAll(t *testing.T, dir, path string, maxBytes int) (lines []string, pages int) {
	t.Helper()
	tool := NewReadFileTool(dir, maxBytes)
	args := map[string]any{"path": path}
	for {
		res := tool.Execute(context.Background(), args)
		if res.Error {
			t.Fatalf("read failed: %s", res.Output)
		}
		if maxBytes > 0 && len(res.Output) > maxBytes {
			t.Fatalf("page is %d bytes, limit %d", len(res.Output), maxBytes)
		}
		pages++
		m := nextOffset.FindStringSubmatch(res.Output)
		body := res.Output
		if m != nil {
			body = body[:strings.LastIndex(body, "\n[Line")]
		}
		for i, l := range strings.Split(strings.TrimSuffix(body, "\n"), "\n") {
			_, text, _ := strings.Cut(l, "\t")
			if i == 0 && args["column"] != nil {
				lines[len(lines)-1] += text // the rest of a split line
				continue
			}
			lines = append(lines, text)
		}
		if m == nil {
			return lines, pages
		}
		n, _ := strconv.Atoi(m[1])
		args["offset"] = float64(n)
		delete(args, "column")
		if m[2] != "" {
			c, _ := strconv.Atoi(m[2])
			args["column"] = float64(c)
		}
	}
}

func TestReadFilePagesCoverWholeFile(t *testing.T) {
	var want []string
	for i := range 5000 {
		want = append(want, fmt.Sprintf("line %d: %s", i, strings.Repeat("é", i%60)))
	}
	dir, path := writeTemp(t, strings.Join(want, "\n")+"\n")

	for _, maxBytes := range []int{0, MinResultBytes, 4096, 32768} {
		got, pages := readAll(t, dir, path, maxBytes)
		if strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Errorf("maxBytes=%d: content differs after paging", maxBytes)
		}
		if (maxBytes == 0) != (pages == 1) {
			t.Errorf("maxBytes=%d: got %d pages", maxBytes, pages)
		}
	}
}

func TestReadFileOffsetAndLimit(t *testing.T) {
	dir, path := writeTemp(t, "a\nb\nc\nd\n")
	res := NewReadFileTool(dir, 32768).Execute(context.Background(),
		map[string]any{"path": path, "offset": float64(2), "limit": float64(2)})
	want := "   2\tb\n   3\tc\n\n[Lines 2-3. The file has more lines. To continue, call read_file with offset=4]"
	if res.Error || res.Output != want {
		t.Errorf("got %q, want %q", res.Output, want)
	}
}

// failAfter returns an error once more than n bytes are read.
type failAfter struct {
	r io.Reader
	n int
}

func (f *failAfter) Read(p []byte) (int, error) {
	if f.n <= 0 {
		return 0, errors.New("read too far")
	}
	n, err := f.r.Read(p)
	f.n -= n
	return n, err
}

func TestReadPageStopsAfterThePage(t *testing.T) {
	big := strings.Repeat("a line of text\n", 1<<20)
	for name, tc := range map[string]struct{ limit, pageBytes int }{
		"lines": {limit: 10},
		"bytes": {pageBytes: 1000},
	} {
		r := &failAfter{r: strings.NewReader(big), n: 8 << 10}
		page, err := readPage(context.Background(), r, 1, 1, tc.limit, tc.pageBytes)
		if err != nil || !nextOffset.MatchString(page) {
			t.Errorf("%s: page ends %q, error %v", name, page[max(0, len(page)-80):], err)
		}
	}
}

func TestReadFileLimitAtEndHasNoFooter(t *testing.T) {
	dir, path := writeTemp(t, "a\nb\n")
	res := NewReadFileTool(dir, 32768).Execute(context.Background(),
		map[string]any{"path": path, "limit": float64(2)})
	if want := "   1\ta\n   2\tb\n"; res.Error || res.Output != want {
		t.Errorf("got %q, want %q", res.Output, want)
	}
}

func TestReadFileSplitsOversizedLines(t *testing.T) {
	for name, want := range map[string][]string{
		"in the middle": {"first", strings.Repeat("é", 10000), "next"},
		"last line":     {"first", strings.Repeat("x", 10000)},
		"only line":     {strings.Repeat("€", 5000)},
		"not UTF-8":     {strings.Repeat("\x80", 5000), "next"},
	} {
		dir, path := writeTemp(t, strings.Join(want, "\n"))
		for _, maxBytes := range []int{MinResultBytes, 4096} {
			got, _ := readAll(t, dir, path, maxBytes)
			if strings.Join(got, "\n") != strings.Join(want, "\n") {
				t.Errorf("%s, maxBytes=%d: content differs after paging", name, maxBytes)
			}
		}
	}
}

func TestReadFileRejectsBadArgs(t *testing.T) {
	dir, path := writeTemp(t, "a\n")
	outside, _ := writeTemp(t, "secret\n")
	for name, args := range map[string]map[string]any{
		"no path":           {},
		"zero offset":       {"path": path, "offset": float64(0)},
		"fractional offset": {"path": path, "offset": 1.5},
		"text limit":        {"path": path, "limit": "ten"},
		"past end":          {"path": path, "offset": float64(9)},
		"zero column":       {"path": path, "column": float64(0)},
		"past end of line":  {"path": path, "column": float64(2)},
		"outside workspace": {"path": filepath.Join(outside, "file.txt")},
	} {
		if res := NewReadFileTool(dir, 32768).Execute(context.Background(), args); !res.Error {
			t.Errorf("%s: expected an error, got %q", name, res.Output)
		}
	}
}

func TestReadFileEmpty(t *testing.T) {
	dir, path := writeTemp(t, "")
	res := NewReadFileTool(dir, 32768).Execute(context.Background(), map[string]any{"path": path})
	if res.Error || res.Output != "" {
		t.Errorf("got %+v", res)
	}
}
