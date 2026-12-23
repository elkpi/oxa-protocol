package ir

import (
	"strings"
)

// schemaPlanner walks one parsed schema against the keyword table of a
// target host dialect and collects its violations (spec/24 §7).
type schemaPlanner struct {
	dialect string // the target host dialect: selects the keyword table
	rewrite bool   // source gemini-schema to json-schema: apply R1–R5
	upper   bool   // source json-schema to gemini-schema: apply R1
	rules   bool   // apply the Table GJ structural rules (N-SC-6)
	cycle   map[*schemaObject]bool
	issues  []SchemaIssue
	changed bool
}

type schemaChild struct {
	node    *schemaObject
	pointer string
}

func (p *schemaPlanner) issue(pointer, keyword, detail string) {
	p.issues = append(p.issues, SchemaIssue{Pointer: pointer, Keyword: keyword, Detail: detail})
}

// walk checks one subschema. Members are visited in document order and the
// edits of the rewriting modes are applied after the visit, so a rule can
// look at a sibling wherever it appears.
func (p *schemaPlanner) walk(object *schemaObject, pointer string, atRoot bool) {
	var children []schemaChild
	// typeState: 0 absent, 1 one type name, 2 a type array, 3 rejected.
	typeState := 0
	// Type issues are found before the member walk because nullable needs the
	// rewritten type. They are emitted when the walk reaches type, so an earlier
	// member is not reported after it (N-SC-11).
	var deferredType []SchemaIssue
	if typeIndex := object.index("type"); typeIndex >= 0 {
		switch {
		case p.rewrite:
			saved := p.issues
			p.issues = nil
			if value := p.rewriteType(object.values[typeIndex], pointer+"/type"); value != nil {
				object.values[typeIndex] = value
			}
			if arr, ok := object.values[typeIndex].(*schemaArray); ok && len(arr.items) == 0 && len(p.issues) == 0 {
				p.issue(pointer+"/type", "type", schemaInvalidValue("type"))
			}
			deferredType = p.issues
			p.issues = saved
			switch {
			case len(deferredType) != 0:
				typeState = 3
			case scalarOf(object.values[typeIndex]).isString():
				typeState = 1
			default:
				typeState = 2
			}
		case p.upper:
			// R1: only a lowercase type name is rewritten; anything else is
			// left for Table G to judge.
			if scalar := scalarOf(object.values[typeIndex]); scalar.isString() && schemaTypeNames[scalar.text] {
				object.values[typeIndex] = schemaText(strings.ToUpper(scalar.text))
				p.changed = true
			}
		}
	}
	dropFormat, dropNullable, widenType := false, false, false
	for i := 0; i < len(object.keys); i++ {
		keyword := object.keys[i]
		value := object.values[i]
		at := pointer + "/" + escapePointer(keyword)
		if p.rewrite {
			if keyword == "type" {
				p.issues = append(p.issues, deferredType...)
				continue
			}
			if keyword == "nullable" {
				switch {
				case scalarOf(value).is('f'):
					dropNullable = true
				case !scalarOf(value).is('t'):
					p.issue(at, "nullable", schemaInvalidValue("nullable"))
				case typeState == 1:
					widenType, dropNullable = true, true
				case typeState == 0 || typeState == 2:
					p.issue(at, "nullable", schemaNullableDetail)
					dropNullable = true
				default:
					// A rejected type already reported its own issue.
					dropNullable = true
				}
				continue
			}
			if keyword == "format" {
				if scalarOf(value).isString() && scalarOf(value).text == "enum" && schemaSiblingArray(object, "enum") {
					dropFormat = true
				} else {
					p.issue(at, "format", schemaNoEquivalent("format"))
				}
				continue
			}
			if schemaIntegerKeywords[keyword] && scalarOf(value).isString() && schemaIntegerText(scalarOf(value).text) {
				object.values[i] = schemaNumberText(scalarOf(value).text)
				p.changed = true
				continue
			}
		}
		shape, known := shapeTable(p.dialect)[keyword]
		if !known {
			p.issue(at, keyword, schemaNoEquivalent(keyword))
			continue
		}
		children = append(children, p.checkShape(value, shape, at, keyword)...)
	}
	if p.rewrite && (dropFormat || dropNullable || widenType) {
		if dropFormat {
			object.remove(object.index("format"))
		}
		if dropNullable {
			object.remove(object.index("nullable"))
		}
		if widenType {
			i := object.index("type")
			object.values[i] = &schemaArray{items: []schemaValue{object.values[i], schemaText("null")}}
		}
		p.changed = true
	}
	if p.rules {
		if ref := object.index("$ref"); ref >= 0 {
			for i, keyword := range object.keys {
				if i != ref && !strings.HasPrefix(keyword, "$") {
					p.issue(pointer, "$ref", schemaRefSiblingDetail)
					break
				}
			}
		}
		if !atRoot {
			if object.index("$defs") >= 0 {
				p.issue(pointer+"/$defs", "$defs", schemaDefsRootDetail)
			}
		}
	}
	if p.cycle[object] {
		p.issue(pointer, "$ref", schemaCyclicRequiredDetail)
	}
	for _, child := range children {
		p.walk(child.node, child.pointer, false)
	}
}

// schemaSiblingArray reports whether object has a keyword member that is an
// array.
func schemaSiblingArray(object *schemaObject, keyword string) bool {
	i := object.index(keyword)
	if i < 0 {
		return false
	}
	_, ok := object.values[i].(*schemaArray)
	return ok
}

// rewriteType applies R1 and R5 to a type member of a Gemini source and
// returns its replacement, or nil when the member stays as it is.
func (p *schemaPlanner) rewriteType(value schemaValue, at string) schemaValue {
	convert := func(text string) (string, bool) {
		name := strings.ToLower(text)
		if name == "type_unspecified" {
			p.issue(at, "type", schemaTypeUnspecifiedDetail)
			return "", false
		}
		if !schemaTypeNames[name] {
			p.issue(at, "type", schemaInvalidValue("type"))
			return "", false
		}
		return name, true
	}
	switch value := value.(type) {
	case *schemaScalar:
		if !value.isString() {
			p.issue(at, "type", schemaInvalidValue("type"))
			return nil
		}
		name, ok := convert(value.text)
		if !ok || name == value.text {
			return nil
		}
		p.changed = true
		return schemaText(name)
	case *schemaArray:
		var items []schemaValue
		changed := false
		for _, item := range value.items {
			scalar := scalarOf(item)
			if !scalar.isString() {
				p.issue(at, "type", schemaInvalidValue("type"))
				return nil
			}
			name, ok := convert(scalar.text)
			if !ok {
				return nil
			}
			if name == scalar.text {
				items = append(items, item)
				continue
			}
			changed = true
			items = append(items, schemaText(name))
		}
		if !changed {
			return nil
		}
		p.changed = true
		return &schemaArray{items: items}
	}
	p.issue(at, "type", schemaInvalidValue("type"))
	return nil
}

// commonIssues returns the violations two host checks share; when they share
// none, the preferred host's violations are the ones to fix (spec/24
// N-SC-9).
func commonIssues(preferred, fallback []SchemaIssue) []SchemaIssue {
	type key struct{ pointer, keyword string }
	other := make(map[key]bool, len(fallback))
	for _, issue := range fallback {
		other[key{issue.Pointer, issue.Keyword}] = true
	}
	common := make([]SchemaIssue, 0, len(preferred))
	for _, issue := range preferred {
		if other[key{issue.Pointer, issue.Keyword}] {
			common = append(common, issue)
		}
	}
	if len(common) == 0 {
		return preferred
	}
	return common
}
