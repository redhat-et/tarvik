package readfile

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/redhat-et/tarvik/internal/workspace"
	"github.com/redhat-et/tarvik/pkg/tools"
)

const (
	// footerReserve keeps room for the paging footer inside maxBytes, so the
	// tool loop never cuts it off.
	footerReserve = 256
	minPageBytes  = 1024
)

type readFileTool struct {
	workspaceDir string
	maxBytes     int
}

// NewReadFileTool creates a new read file tool scoped to the given workspace.
// maxBytes limits the size of one result, including the paging footer; pass
// the tool loop's MaxResultBytes. Zero or less means no limit.
func NewReadFileTool(workspaceDir string, maxBytes int) tools.Tool {
	return &readFileTool{workspaceDir: workspaceDir, maxBytes: maxBytes}
}

func (t *readFileTool) Name() string { return "read_file" }
func (t *readFileTool) Description() string {
	return "Read a file and return its contents with numbered lines. " +
		"Large files are returned in pages: when the result ends with a " +
		"\"To continue\" note, call read_file again with that offset."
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

	output, err := readPage(ctx, f, offset, limit, t.pageBytes())
	if err != nil {
		return tools.Errorf("Error reading file: %s", err)
	}
	return tools.OK(output)
}

func (t *readFileTool) pageBytes() int {
	if t.maxBytes <= 0 {
		return 0
	}
	return max(t.maxBytes-footerReserve, minPageBytes)
}

// readPage returns numbered lines starting at offset. It stops at limit lines
// or pageBytes bytes (zero means no limit) and only ever breaks between lines,
// except that a single line longer than a whole page is shortened.
func readPage(ctx context.Context, r io.Reader, offset, limit, pageBytes int) (string, error) {
	br := bufio.NewReader(r)
	var page strings.Builder
	total, last := 0, 0
	full := false

	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		line, err := br.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return "", err
		}
		if line != "" {
			total++
			if total >= offset && !full {
				entry := fmt.Sprintf("%4d\t%s\n", total, strings.TrimSuffix(line, "\n"))
				if pageBytes > 0 && len(entry) > pageBytes {
					const note = " [line shortened]\n"
					entry = strings.ToValidUTF8(entry[:pageBytes-len(note)], "") + note
				}
				if pageBytes > 0 && page.Len()+len(entry) > pageBytes {
					full = true
				} else {
					page.WriteString(entry)
					last = total
					full = limit > 0 && last-offset+1 >= limit
				}
			}
		}
		if err != nil {
			break
		}
	}

	if offset > 1 && offset > total {
		return "", fmt.Errorf("offset %d is past the end of the file (%d lines)", offset, total)
	}
	if last < total {
		fmt.Fprintf(&page, "\n[Lines %d-%d of %d. To continue, call read_file with offset=%d]",
			offset, last, total, last+1)
	}
	return page.String(), nil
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
