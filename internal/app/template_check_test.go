package app

import (
	"testing"
	"text/template/parse"
)

// TestTemplatesStaticIntegrity parses every embedded page template and walks
// its AST to verify: (1) every page defines "title" and "content", (2) every
// {{template "name" ...}} target exists in that page's template set, (3) every
// literal {{asset "..."}} path exists in web.Static, and (4) no template calls
// the removed untyped dict helper (R114).
func TestTemplatesStaticIntegrity(t *testing.T) {
	tmpls, err := parseTemplates()
	if err != nil {
		t.Fatalf("parseTemplates: %v", err)
	}
	if len(tmpls.pages) == 0 {
		t.Fatal("no page templates parsed")
	}

	for pageName, tmpl := range tmpls.pages {
		if tmpl.Lookup("title") == nil {
			t.Errorf("page %q does not define block/template \"title\"", pageName)
		}
		if tmpl.Lookup("content") == nil {
			t.Errorf("page %q does not define block/template \"content\"", pageName)
		}
		for _, sub := range tmpl.Templates() {
			if sub.Tree == nil || sub.Tree.Root == nil {
				continue
			}
			walkNodes(sub.Tree.Root, func(n parse.Node) {
				switch node := n.(type) {
				case *parse.TemplateNode:
					if tmpl.Lookup(node.Name) == nil {
						t.Errorf("page %q (in %q) references undefined template %q", pageName, sub.Name(), node.Name)
					}
				case *parse.CommandNode:
					if len(node.Args) == 0 {
						return
					}
					ident, ok := node.Args[0].(*parse.IdentifierNode)
					if !ok {
						return
					}
					if ident.Ident == "dict" {
						t.Errorf("page %q (in %q) calls untyped dict helper", pageName, sub.Name())
					}
					if ident.Ident == "asset" && len(node.Args) >= 2 {
						if lit, ok := node.Args[1].(*parse.StringNode); ok {
							if _, exists := tmpls.assets[lit.Text]; !exists {
								t.Errorf("page %q (in %q) references missing static asset %q", pageName, sub.Name(), lit.Text)
							}
						}
					}
				}
			})
		}
	}
}

func walkNodes(n parse.Node, fn func(parse.Node)) {
	if n == nil {
		return
	}
	fn(n)
	switch node := n.(type) {
	case *parse.ListNode:
		if node != nil {
			for _, child := range node.Nodes {
				walkNodes(child, fn)
			}
		}
	case *parse.ActionNode:
		walkNodes(node.Pipe, fn)
	case *parse.PipeNode:
		if node != nil {
			for _, cmd := range node.Cmds {
				walkNodes(cmd, fn)
			}
		}
	case *parse.CommandNode:
		for _, arg := range node.Args {
			walkNodes(arg, fn)
		}
	case *parse.TemplateNode:
		walkNodes(node.Pipe, fn)
	case *parse.IfNode:
		walkNodes(node.Pipe, fn)
		walkNodes(node.List, fn)
		walkNodes(node.ElseList, fn)
	case *parse.RangeNode:
		walkNodes(node.Pipe, fn)
		walkNodes(node.List, fn)
		walkNodes(node.ElseList, fn)
	case *parse.WithNode:
		walkNodes(node.Pipe, fn)
		walkNodes(node.List, fn)
		walkNodes(node.ElseList, fn)
	}
}
