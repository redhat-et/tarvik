package readfile

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

var nextOffset = regexp.MustCompile(`offset=(\d+)\]$`)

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
		m := nextOffset.FindStringSubmatchIndex(res.Output)
		body := res.Output
		if m != nil {
			body = body[:strings.LastIndex(body, "\n[Lines ")]
		}
		for _, l := range strings.Split(strings.TrimSuffix(body, "\n"), "\n") {
			_, text, _ := strings.Cut(l, "\t")
			lines = append(lines, text)
		}
		if m == nil {
			return lines, pages
		}
		n, _ := strconv.Atoi(res.Output[m[2]:m[3]])
		args["offset"] = float64(n)
	}
}

func TestReadFilePagesCoverWholeFile(t *testing.T) {
	var want []string
	for i := range 5000 {
		want = append(want, fmt.Sprintf("line %d: %s", i, strings.Repeat("é", i%60)))
	}
	dir, path := writeTemp(t, strings.Join(want, "\n")+"\n")

	for _, maxBytes := range []int{0, 4096, 32768} {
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
	want := "   2\tb\n   3\tc\n\n[Lines 2-3 of 4. To continue, call read_file with offset=4]"
	if res.Error || res.Output != want {
		t.Errorf("got %q, want %q", res.Output, want)
	}
}

func TestReadFileShortensOversizedLine(t *testing.T) {
	dir, path := writeTemp(t, strings.Repeat("é", 10000)+"\nnext\n")
	got, pages := readAll(t, dir, path, 4096)
	if pages != 2 || len(got) != 2 || got[1] != "next" {
		t.Fatalf("pages=%d lines=%d", pages, len(got))
	}
	if !strings.HasSuffix(got[0], "[line shortened]") {
		t.Error("missing shortened marker")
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
