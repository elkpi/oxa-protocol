package ir

import (
	"strconv"
	"strings"
)

// schemaPlanner walks one parsed schema against the keyword table of a
// target host dialect and collects its violations (spec/24 §7).
type schemaPlanner struct {
	dialect string // the target host dialect: selects the keyword table
	rewrite bool   // source gemini-schema to json-schema: apply R1–R5
	upper   bool   // source json-schema to gemini-schema: apply R1
	rules   bool   // apply the Table GJ structural rules (N-SC-6)
	host    string // host profile of N-SC-18: "" off, or a SchemaHost value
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
		hostAllowed := p.host == "" || hostTables[p.host][keyword]
		if !known {
			if p.host != "" {
				// A keyword neither table knows is reported in the host's
				// own wording, unless Table A rule 3 covers it beside an
				// anyOf (the structural pass reports that combination).
				if p.host != SchemaHostAnthropic || !hostAnyOfSiblings[keyword] || object.index("anyOf") < 0 {
					p.issue(at, keyword, schemaHostNoEquivalent(keyword))
					continue
				}
			} else {
				p.issue(at, keyword, schemaNoEquivalent(keyword))
				continue
			}
		} else if !hostAllowed {
			// In Table J but outside the host table (spec/24 N-SC-19/20):
			// refused here, except a constraint keyword beside an anyOf,
			// which the structural pass reports once as rule 3 (N-SC-22)
			// and whose subschemas keep their own Table J checks.
			if p.host != SchemaHostAnthropic || !hostAnyOfSiblings[keyword] || object.index("anyOf") < 0 {
				p.issue(at, keyword, schemaHostNoEquivalent(keyword))
				continue
			}
		} else if p.host != "" {
			p.hostMember(keyword, value, at)
		}
		children = append(children, p.checkShape(value, shape, at, keyword)...)
	}
	if p.host != "" {
		p.hostStructural(object, pointer, atRoot)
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
	var common []SchemaIssue
	for _, issue := range preferred {
		for _, other := range fallback {
			if issue.Pointer == other.Pointer && issue.Keyword == other.Keyword {
				common = append(common, issue)
				break
			}
		}
	}
	if len(common) == 0 {
		return preferred
	}
	return common
}

// hostMember checks one member against the host profile's table: the
// whitelist, the format value domain, the Table A scalar domains, and
// the mandatory false of additionalProperties (spec/24 N-SC-19, N-SC-20).
func (p *schemaPlanner) hostMember(keyword string, value schemaValue, at string) {
	if !hostTables[p.host][keyword] {
		return // reported by the whitelist branch above
	}
	switch keyword {
	case "$ref":
		if s := scalarOf(value); s.isString() && !strings.HasPrefix(s.text, "#") {
			p.issue(at, keyword, schemaHostRefInternalDetail)
		}
	case "format":
		if s := scalarOf(value); !s.isString() || !hostFormatValues[p.host][s.text] {
			p.issue(at, keyword, schemaInvalidValue(keyword))
		}
	case "minItems":
		if p.host == SchemaHostAnthropic {
			if s := scalarOf(value); !s.is('n') || (s.raw != "0" && s.raw != "1") {
				p.issue(at, keyword, schemaInvalidValue(keyword))
			}
		}
	case "enum":
		if p.host == SchemaHostAnthropic {
			if arr, ok := value.(*schemaArray); ok {
				for _, item := range arr.items {
					if !hostScalarEnum(item) {
						p.issue(at, keyword, schemaInvalidValue(keyword))
						break
					}
				}
			}
		}
	case "const":
		if p.host == SchemaHostAnthropic && !hostScalarEnum(value) {
			p.issue(at, keyword, schemaInvalidValue(keyword))
		}
	case "additionalProperties":
		if s := scalarOf(value); !s.is('f') {
			p.issue(at, keyword, schemaInvalidValue(keyword))
		}
	}
}

// hostIsObjectSchema reports whether a subschema is an object schema for
// the structural rules (spec/24 N-SC-18): a type naming object, or no
// type with properties.
func hostIsObjectSchema(object *schemaObject) bool {
	ti := object.index("type")
	if ti < 0 {
		return object.index("properties") >= 0
	}
	switch value := object.values[ti].(type) {
	case *schemaScalar:
		return value.isString() && value.text == "object"
	case *schemaArray:
		for _, item := range value.items {
			if s := scalarOf(item); s.isString() && s.text == "object" {
				return true
			}
		}
	}
	return false
}

// hostStructural applies the structural rules of the host profile to one
// subschema, after its members are checked (spec/24 N-SC-19 rules 1–3,
// N-SC-20 rules 1 and 3–5). Cycle members come from the reference-graph
// pass of N-SC-21, not from here.
func (p *schemaPlanner) hostStructural(object *schemaObject, pointer string, atRoot bool) {
	if p.host == SchemaHostAnthropic {
		// Rule 3: one loss for the combination, at the anyOf member
		// position (N-SC-22).
		if object.index("anyOf") >= 0 {
			for _, keyword := range object.keys {
				if keyword != "anyOf" && hostAnyOfSiblings[keyword] {
					p.issue(pointer+"/anyOf", "anyOf", schemaAnyOfSiblingDetail)
					break
				}
			}
		}
		// Rules 4 and 5: allOf composition, on two or more members.
		if ai := object.index("allOf"); ai >= 0 {
			if arr, ok := object.values[ai].(*schemaArray); ok && len(arr.items) >= 2 {
				members := make([]*schemaObject, 0, len(arr.items))
				for _, item := range arr.items {
					member, _ := item.(*schemaObject)
					members = append(members, member)
				}
				for mi, member := range members {
					if member == nil {
						continue
					}
					// Rule 5: a member directly carrying a composition keyword.
					for _, nested := range []string{"$ref", "anyOf", "allOf"} {
						if member.index(nested) >= 0 {
							at := pointer + "/allOf/" + strconv.Itoa(mi) + "/" + nested
							p.issue(at, nested, schemaAllOfNestedDetail(nested))
						}
					}
					// Rule 4: directly declared types disjoint from an earlier
					// member's, reported once at the later member.
					if types := hostTypeSet(member); len(types) != 0 {
						for _, earlier := range members[:mi] {
							if earlier == nil {
								continue
							}
							other := hostTypeSet(earlier)
							if len(other) == 0 {
								continue
							}
							disjoint := true
							for name := range other {
								if types[name] {
									disjoint = false
									break
								}
							}
							if disjoint {
								p.issue(pointer+"/allOf/"+strconv.Itoa(mi), "allOf", schemaAllOfConflictDetail)
								break
							}
						}
					}
				}
			}
		}
	}
	// Rules on every object schema: an explicit additionalProperties: false
	// (Table O rule 2, Table A rule 1) and, on OpenAI, every property in
	// required (Table O rule 3).
	if hostIsObjectSchema(object) {
		if object.index("additionalProperties") < 0 {
			p.issue(pointer, "additionalProperties", schemaHostAdditionalPropertiesDetail)
		}
		if p.host == SchemaHostOpenAIStrict {
			required := map[string]bool{}
			if ri := object.index("required"); ri >= 0 {
				if arr, ok := object.values[ri].(*schemaArray); ok {
					for _, item := range arr.items {
						if s := scalarOf(item); s.isString() {
							required[s.text] = true
						}
					}
				}
			}
			if pi := object.index("properties"); pi >= 0 {
				if props, ok := object.values[pi].(*schemaObject); ok {
					for _, name := range props.keys {
						if !required[name] {
							p.issue(pointer+"/properties/"+escapePointer(name), "required", schemaHostRequiredDetail)
						}
					}
				}
			}
		}
	}
	// Table O rule 1: the root is a single-type object and not an anyOf.
	if atRoot && p.host == SchemaHostOpenAIStrict {
		rootObject := false
		if ti := object.index("type"); ti >= 0 {
			if s := scalarOf(object.values[ti]); s.isString() && s.text == "object" {
				rootObject = true
			}
		}
		if object.index("anyOf") >= 0 {
			rootObject = false
		}
		if !rootObject {
			p.issue("", "type", schemaHostRootDetail)
		}
	}
}

// hostTypeSet collects the type names a subschema directly declares.
func hostTypeSet(object *schemaObject) map[string]bool {
	ti := object.index("type")
	if ti < 0 {
		return nil
	}
	set := map[string]bool{}
	switch value := object.values[ti].(type) {
	case *schemaScalar:
		if value.isString() {
			set[value.text] = true
		}
	case *schemaArray:
		for _, item := range value.items {
			if s := scalarOf(item); s.isString() {
				set[s.text] = true
			}
		}
	}
	return set
}
