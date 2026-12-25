package contract

import (
	"cmp"
	"maps"
	"slices"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
)

// reference is a variable or local that a block names. An engine refuses the whole
// module when it is not declared, also inside can and with a count of 0.
type reference struct {
	node string
	at   hcl.Range
}

// providerBlock is held apart, because an engine reads one only if the module uses
// that provider.
type providerBlock struct {
	address string
	reads   []reference
}

const (
	resourceBlock  = "resource"
	dataBlock      = "data"
	ephemeralBlock = "ephemeral"
	moduleBlock    = "module"
	dynamicBlock   = "dynamic"
	localsBlock    = "locals"

	providerWord = "provider" // a block, and an argument that names one
	dependsOn    = "depends_on"
)

// recordReferences notes what a block outside variables and locals names. It knows
// the language and no provider's schema.
func (m *Module) recordReferences(b *hclsyntax.Block) {
	switch b.Type {
	case resourceBlock, dataBlock, ephemeralBlock:
		if len(b.Labels) > 0 {
			m.useProvider(b)
		}
	case "check":
		for _, inner := range b.Body.Blocks {
			if inner.Type != dataBlock {
				continue
			}
			m.references = append(m.references, quotedDependencies(inner)...)
			if len(inner.Labels) > 0 {
				m.useProvider(inner)
			}
		}
	case "import":
		m.references = append(m.references, importReads(b)...)
		return
	case providerWord:
		if len(b.Labels) == 1 {
			m.providers = append(m.providers, providerBlock{address: providerAddress(b.Labels[0], b.Body.Attributes["alias"]), reads: readsOf(b, nil)})
		}
		return
	case moduleBlock, "output":
	default:
		return
	}
	m.references = append(m.references, readsOf(b, nil)...)
	m.references = append(m.references, quotedDependencies(b)...)
}

// quotedDependencies finds references written as text, the old form that engines
// still read in depends_on. That is an argument of the block itself: a provider can
// give the same name to an argument deeper down, where it holds plain text.
func quotedDependencies(b *hclsyntax.Block) []reference {
	a := b.Body.Attributes[dependsOn]
	if a == nil {
		return nil
	}
	var out []reference
	items, _ := hcl.ExprList(a.Expr) // nothing when it is no list, which engines refuse
	for _, item := range items {
		quoted, ok := item.(*hclsyntax.TemplateExpr)
		if !ok {
			continue
		}
		text, ds := quoted.Value(nil)
		if ds.HasErrors() || !text.IsKnown() || text.IsNull() {
			continue
		}
		tr, ds := hclsyntax.ParseTraversalAbs([]byte(text.AsString()), quoted.Range().Filename, quoted.Range().Start)
		if r, ok := referenceOf(tr); ok && !ds.HasErrors() {
			r.at = quoted.Range()
			out = append(out, r)
		}
	}
	return out
}

// importReads lists what an import block names. With a for_each the engines read the
// rest once for each item, so perhaps never, and only the for_each itself counts.
func importReads(b *hclsyntax.Block) []reference {
	if a := b.Body.Attributes[metaForEach]; a != nil {
		return referencesIn(a.Expr, nil)
	}
	var out []reference
	for _, name := range []string{"id", "identity"} {
		if a := b.Body.Attributes[name]; a != nil {
			out = append(out, referencesIn(a.Expr, nil)...)
		}
	}
	if a := b.Body.Attributes["to"]; a != nil {
		out = append(out, referencesInKeys(a.Expr, nil)...)
	}
	return out
}

// referenceOf returns the variable or local that a traversal starts with.
func referenceOf(tr hcl.Traversal) (reference, bool) {
	if len(tr) < 2 || tr.IsRelative() || (tr.RootName() != varRoot && tr.RootName() != localRoot) {
		return reference{}, false
	}
	attr, ok := tr[1].(hcl.TraverseAttr)
	return reference{node: tr.RootName() + "." + attr.Name, at: tr.SourceRange()}, ok
}

func referencesIn(expr hclsyntax.Expression, bound []string) []reference {
	var out []reference
	for _, tr := range expr.Variables() {
		if r, ok := referenceOf(tr); ok && !slices.Contains(bound, tr.RootName()) {
			out = append(out, r)
		}
	}
	return out
}

// referencesInKeys reads an address, such as module.a[var.key].b.c. Only what stands
// between brackets is an expression: provider = local.b is a configuration of the
// provider "local".
func referencesInKeys(address hclsyntax.Expression, bound []string) []reference {
	switch e := address.(type) {
	case *hclsyntax.IndexExpr:
		return append(referencesInKeys(e.Collection, bound), referencesIn(e.Key, bound)...)
	case *hclsyntax.RelativeTraversalExpr:
		return referencesInKeys(e.Source, bound)
	case *hclsyntax.ObjectConsExpr: // the providers of a module
		var out []reference
		for _, item := range e.Items {
			out = append(out, referencesInKeys(item.ValueExpr, bound)...)
		}
		return out
	}
	return nil
}

// useProvider notes the provider configuration of a resource: the one it names, or
// else the default one of the provider its type starts with.
func (m *Module) useProvider(b *hclsyntax.Block) {
	address, _, _ := strings.Cut(b.Labels[0], "_")
	if a := b.Body.Attributes[providerWord]; a != nil {
		if tr, ds := hcl.AbsTraversalForExpr(a.Expr); !ds.HasErrors() {
			address = traversalName(tr)
		} else if text, ds := a.Expr.Value(nil); !ds.HasErrors() && text.IsKnown() && !text.IsNull() && text.Type() == cty.String {
			address = text.AsString() // the old quoted form
		}
	}
	if m.usedProviders == nil {
		m.usedProviders = map[string]bool{}
	}
	m.usedProviders[address] = true
}

func providerAddress(name string, alias *hclsyntax.Attribute) string {
	if alias == nil {
		return name
	}
	text, ds := alias.Expr.Value(nil)
	if ds.HasErrors() || !text.IsKnown() || text.IsNull() || text.Type() != cty.String {
		return "" // no resource can use it
	}
	return name + "." + text.AsString()
}

func traversalName(tr hcl.Traversal) string {
	name := tr.RootName()
	if len(tr) > 1 {
		if attr, ok := tr[1].(hcl.TraverseAttr); ok {
			name += "." + attr.Name
		}
	}
	return name
}

// readsOf lists the var and local references in a block, in the order of the file.
// Bound holds names that a dynamic block gives a meaning of its own. HCL itself
// leaves out the names a for expression binds.
//
// Some places look like references and are none: an address, see referencesInKeys,
// and ignore_changes = [local.size], an attribute of the resource.
func readsOf(b *hclsyntax.Block, bound []string) []reference {
	var out []reference
	inner := bound
	if b.Type == dynamicBlock && len(b.Labels) == 1 {
		inner = append(slices.Clone(bound), iteratorName(b))
	}
	for _, name := range slices.Sorted(maps.Keys(b.Body.Attributes)) {
		expr := b.Body.Attributes[name].Expr
		switch {
		case b.Type == "lifecycle" && (name == "ignore_changes" || name == "replace_triggered_by"),
			b.Type == dynamicBlock && name == "iterator":
			continue
		case (b.Type == resourceBlock || b.Type == dataBlock || b.Type == ephemeralBlock) && name == providerWord,
			b.Type == moduleBlock && name == "providers":
			out = append(out, referencesInKeys(expr, inner)...)
		case b.Type == dynamicBlock && name == metaForEach:
			out = append(out, referencesIn(expr, bound)...) // the iterator does not exist yet
		default:
			out = append(out, referencesIn(expr, inner)...)
		}
	}
	provisioned := slices.ContainsFunc(b.Body.Blocks, func(x *hclsyntax.Block) bool { return x.Type == "provisioner" })
	for _, nested := range b.Body.Blocks {
		if nested.Type == "connection" && b.Type == resourceBlock && !provisioned {
			continue // nothing connects, so an engine does not read it
		}
		out = append(out, readsOf(nested, inner)...)
	}
	slices.SortStableFunc(out, func(a, b reference) int { return cmp.Compare(a.at.Start.Byte, b.at.Start.Byte) })
	return out
}

func iteratorName(b *hclsyntax.Block) string {
	if a := b.Body.Attributes["iterator"]; a != nil {
		if name := hcl.ExprAsKeyword(a.Expr); name != "" {
			return name
		}
	}
	return b.Labels[0]
}

// undeclared returns the first name that a block uses and nobody declares. A module
// that is only partly loaded has none, since another file may declare it.
func (m *Module) undeclared() (reference, bool) {
	if m.partial {
		return reference{}, false
	}
	reads := slices.Clone(m.references)
	for _, p := range m.providers {
		if m.usedProviders[p.address] {
			reads = append(reads, p.reads...)
		}
	}
	for _, r := range reads {
		if name, isVariable := strings.CutPrefix(r.node, varRoot+"."); isVariable && m.Variables[name] == nil {
			return r, true
		} else if name, isLocal := strings.CutPrefix(r.node, localRoot+"."); isLocal && m.Locals[name] == nil {
			return r, true
		}
	}
	return reference{}, false
}
