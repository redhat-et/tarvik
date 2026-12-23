package readfile

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/redhat-et/tarvik/internal/workspace"
	"github.com/redhat-et/tarvik/pkg/tools"
)

// MinResultBytes is the smallest useful size limit: room for a short page and
// its footer.
const MinResultBytes = 1024

// footerReserve keeps room for the paging footer inside maxBytes, so the tool
// loop never cuts it off.
const footerReserve = 256

type readFileTool struct {
	workspaceDir string
	maxBytes     int
}

// NewReadFileTool creates a new read file tool scoped to the given workspace.
// maxBytes limits the size of one result, including the paging footer; pass
// the tool loop's MaxResultBytes. Zero or less means no limit, and smaller
// limits than MinResultBytes are raised to it.
func NewReadFileTool(workspaceDir string, maxBytes int) tools.Tool {
	return &readFileTool{workspaceDir: workspaceDir, maxBytes: maxBytes}
}

func (t *readFileTool) Name() string { return "read_file" }
func (t *readFileTool) Description() string {
	return "Read a file and return its contents with numbered lines. " +
		"Large files are returned in pages: when the result ends with a " +
		"\"To continue\" note, call read_file again with the given arguments."
}
func (t *readFileTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"path": map[string]any{
				"type":        "string",
				"description": "Path to the file to read",
			},
			"offset": map[string]any{
				"type":        "integer",
				"description": "Line number to start from (default 1)",
			},
			"column": map[string]any{
				"type": "integer",
				"description": "Byte position to start from in the first line, to continue " +
					"a line longer than a page (default 1)",
			},
			"limit": map[string]any{
				"type":        "integer",
				"description": "Maximum number of lines to return (default: as many as fit)",
			},
		},
		"required": []string{"path"},
	}
}

func (t *readFileTool) Execute(ctx context.Context, args map[string]any) *tools.ToolResult {
	path, ok := args["path"].(string)
	if !ok || path == "" {
		return tools.Errorf("path is required")
	}
	offset, err := positiveInt(args, "offset", 1)
	if err != nil {
		return tools.Errorf("%s", err)
	}
	column, err := positiveInt(args, "column", 1)
	if err != nil {
		return tools.Errorf("%s", err)
	}
	limit, err := positiveInt(args, "limit", 0)
	if err != nil {
		return tools.Errorf("%s", err)
	}

	if t.workspaceDir != "" {
		if !workspace.IsInsideWorkspace(path, t.workspaceDir) {
			return tools.Errorf("Access denied: path outside workspace")
		}
	}

	f, err := os.Open(path)
	if err != nil {
		return tools.Errorf("Error reading file: %s", err)
	}
	defer func() { _ = f.Close() }()

	output, err := readPage(ctx, f, offset, column, limit, t.pageBytes())
	if err != nil {
		return tools.Errorf("Error reading file: %s", err)
	}
	return tools.OK(output)
}

func (t *readFileTool) pageBytes() int {
	if t.maxBytes <= 0 {
		return 0
	}
	return max(t.maxBytes, MinResultBytes) - footerReserve
}

// readPage returns numbered lines starting at byte column of line offset. It
// stops at limit lines or pageBytes bytes (zero means no limit) and breaks
// between lines, except that a line longer than a whole page is split across
// pages. It reads at most one line past the page, to find out whether the file
// continues.
func readPage(ctx context.Context, r io.Reader, offset, column, limit, pageBytes int) (string, error) {
	br := bufio.NewReader(r)
	var page strings.Builder
	line, last := 0, 0
	full, more := false, false

	for !more {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		text, err := br.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return "", err
		}
		if text != "" {
			line++
			if line >= offset {
				text = strings.TrimSuffix(text, "\n")
				start := 0
				if line == offset && column > 1 {
					start = column - 1
					if start >= len(text) {
						return "", fmt.Errorf("column %d is past the end of line %d (%d bytes)",
							column, line, len(text))
					}
				}
				entry := fmt.Sprintf("%4d\t%s\n", line, text[start:])
				if pageBytes > 0 && len(entry) > pageBytes && page.Len() == 0 {
					overhead := len(entry) - len(text[start:])
					end := runeStart(text, start+pageBytes-overhead)
					fmt.Fprintf(&page, "%4d\t%s\n\n[Line %d continues. To continue, "+
						"call read_file with offset=%d and column=%d]",
						line, text[start:end], line, line, end+1)
					return page.String(), nil
				}
				if full || (pageBytes > 0 && page.Len()+len(entry) > pageBytes) {
					more = true
				} else {
					page.WriteString(entry)
					last = line
					full = limit > 0 && last-offset+1 >= limit
				}
			}
		}
		if err != nil {
			break
		}
	}

	if more {
		fmt.Fprintf(&page, "\n[Lines %d-%d. The file has more lines. To continue, call read_file with offset=%d]",
			offset, last, last+1)
	} else if offset > 1 && offset > line {
		return "", fmt.Errorf("offset %d is past the end of the file (%d lines)", offset, line)
	}
	return page.String(), nil
}

// runeStart moves i back to the start of the UTF-8 character it points into, so
// that a line is not split inside a character.
func runeStart(s string, i int) int {
	for back := 0; back < utf8.UTFMax && i-back > 0; back++ {
		if utf8.RuneStart(s[i-back]) {
			return i - back
		}
	}
	return i // not UTF-8
}

// positiveInt reads an optional integer argument. JSON numbers arrive as float64.
func positiveInt(args map[string]any, key string, def int) (int, error) {
	raw, ok := args[key]
	if !ok || raw == nil {
		return def, nil
	}
	var n int
	switch v := raw.(type) {
	case float64:
		n = int(v)
		if float64(n) != v {
			return 0, fmt.Errorf("%s must be a whole number", key)
		}
	case int:
		n = v
	default:
		return 0, fmt.Errorf("%s must be a number", key)
	}
	if n < 1 {
		return 0, fmt.Errorf("%s must be 1 or greater", key)
	}
	return n, nil
}
