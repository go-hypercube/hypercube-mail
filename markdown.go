package mail

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"html"
	"strings"

	"github.com/yuin/goldmark/ast"
	gmhtml "github.com/yuin/goldmark/renderer/html"
	"github.com/yuin/goldmark/util"
)

// markdownText renders the CommonMark AST as readable paragraphs, lists, code,
// image descriptions, and links. Raw HTML is omitted as in the safe HTML output.
func markdownText(ctx context.Context, source []byte, document ast.Node) (string, error) {
	var out strings.Builder
	var inline bytes.Buffer
	buffer := bufio.NewWriter(&inline)
	writer := gmhtml.NewWriter()
	depth := 0
	err := ast.Walk(document, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if err := ctx.Err(); err != nil {
			return ast.WalkStop, err
		}
		switch node := n.(type) {
		case *ast.Text:
			if entering {
				// Use the Markdown renderer's own escaping/entity rules, then decode
				// its HTML representation exactly once to obtain the displayed text.
				inline.Reset()
				buffer.Reset(&inline)
				if node.IsRaw() {
					writer.RawWrite(buffer, node.Value(source))
				} else {
					writer.Write(buffer, node.Value(source))
				}
				if err := buffer.Flush(); err != nil {
					return ast.WalkStop, err
				}
				out.WriteString(html.UnescapeString(inline.String()))
				if node.SoftLineBreak() || node.HardLineBreak() {
					out.WriteByte('\n')
				}
			}
		case *ast.String:
			if entering {
				out.Write(node.Value)
			}
		case *ast.CodeSpan:
			if entering {
				for c := n.FirstChild(); c != nil; c = c.NextSibling() {
					if text, ok := c.(*ast.Text); ok {
						out.Write(text.Value(source))
					}
				}
				return ast.WalkSkipChildren, nil
			}
		case *ast.FencedCodeBlock, *ast.CodeBlock:
			if entering {
				lines := n.Lines()
				for i := 0; i < lines.Len(); i++ {
					line := lines.At(i)
					out.Write(line.Value(source))
				}
				out.WriteByte('\n')
				return ast.WalkSkipChildren, nil
			}
		case *ast.Link:
			if !entering {
				out.WriteString(" (" + string(util.URLEscape(node.Destination, true)) + ")")
			}
		case *ast.Image:
			if !entering {
				out.WriteString(" (" + string(util.URLEscape(node.Destination, true)) + ")")
			}
		case *ast.AutoLink:
			if entering {
				out.Write(node.Label(source))
				return ast.WalkSkipChildren, nil
			}
		case *ast.RawHTML, *ast.HTMLBlock:
			return ast.WalkSkipChildren, nil
		case *ast.List:
			if entering {
				if depth > 0 {
					out.WriteByte('\n')
				}
				depth++
			} else {
				depth--
				out.WriteByte('\n')
			}
		case *ast.ListItem:
			if entering {
				out.WriteString(strings.Repeat("  ", max(depth-1, 0)))
				list := n.Parent().(*ast.List)
				if list.IsOrdered() {
					index := list.Start
					for p := n.PreviousSibling(); p != nil; p = p.PreviousSibling() {
						index++
					}
					fmt.Fprintf(&out, "%d. ", index)
				} else {
					out.WriteString("- ")
				}
			} else {
				out.WriteByte('\n')
			}
		case *ast.Paragraph, *ast.Heading:
			if !entering {
				out.WriteString("\n\n")
			}
		case *ast.ThematicBreak:
			if entering {
				out.WriteString("\n---\n")
			}
		}
		return ast.WalkContinue, nil
	})
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out.String()), nil
}
