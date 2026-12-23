package ir

import (
	"strconv"
	"strings"
)

// Reference-graph analysis of N-SC-21 (spec/24 §5a). The graph's nodes
// are the subschemas of one site; edges follow internal `$ref` values and
// the container members. Table GJ analyzes the graph with property edges
// that enter a non-required property dropped; Table A analyzes the full
// graph. Every node on a cycle is one violation.

type refEdge struct {
	to       *schemaObject
	ref      bool // a $ref edge
	property bool // a property edge, entering properties[name]
	required bool // a property edge entering a required property
}

type refNode struct {
	pointer string
	edges   []refEdge
}

// refGraph walks the schema tree in pre-order and numbers its nodes. The
// walk order is the loss order of N-SC-11.
func refGraph(root *schemaObject) (map[*schemaObject]*refNode, []*schemaObject) {
	nodes := map[*schemaObject]*refNode{}
	var order []*schemaObject
	var visit func(object *schemaObject, pointer string)
	visit = func(object *schemaObject, pointer string) {
		if _, seen := nodes[object]; seen {
			return
		}
		node := &refNode{pointer: pointer}
		nodes[object] = node
		order = append(order, object)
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
		for i, keyword := range object.keys {
			value := object.values[i]
			at := pointer + "/" + escapePointer(keyword)
			switch keyword {
			case "$ref":
				if s := scalarOf(value); s.isString() {
					if target := decodeRefTarget(root, s.text); target != nil {
						node.edges = append(node.edges, refEdge{to: target, ref: true})
					}
				}
			case "properties":
				if props, ok := value.(*schemaObject); ok {
					for pi, name := range props.keys {
						if child, ok := props.values[pi].(*schemaObject); ok {
							node.edges = append(node.edges, refEdge{to: child, property: true, required: required[name]})
							visit(child, at+"/"+escapePointer(name))
						}
					}
				}
			case "$defs", "definitions", "patternProperties", "dependentSchemas":
				if group, ok := value.(*schemaObject); ok {
					for gi, name := range group.keys {
						if child, ok := group.values[gi].(*schemaObject); ok {
							node.edges = append(node.edges, refEdge{to: child})
							visit(child, at+"/"+escapePointer(name))
						}
					}
				}
			case "items", "contains", "propertyNames", "unevaluatedItems",
				"unevaluatedProperties", "not", "if", "then", "else", "contentSchema",
				"additionalProperties":
				if child, ok := value.(*schemaObject); ok {
					node.edges = append(node.edges, refEdge{to: child})
					visit(child, at)
				}
			case "prefixItems", "anyOf", "allOf", "oneOf":
				if arr, ok := value.(*schemaArray); ok {
					for idx, item := range arr.items {
						if child, ok := item.(*schemaObject); ok {
							node.edges = append(node.edges, refEdge{to: child})
							visit(child, at+"/"+strconv.Itoa(idx))
						}
					}
				}
			}
		}
	}
	visit(root, "")
	return nodes, order
}

// decodeRefTarget resolves the internal reference of N-SC-21: "#" or
// "#/segments" over the member names of properties, $defs, and
// definitions, over the element indexes of items, prefixItems, anyOf,
// allOf, and oneOf, and through an object-valued additionalProperties. A
// reference it cannot resolve returns nil.
func decodeRefTarget(root *schemaObject, ref string) *schemaObject {
	if ref == "#" {
		return root
	}
	if !strings.HasPrefix(ref, "#/") {
		return nil
	}
	segments := strings.Split(ref[2:], "/")
	current := root
	inGroup := false
	for i := 0; i < len(segments); i++ {
		segment := unescapeSegment(segments[i])
		if inGroup {
			if member := schemaMember(current, segment); member != nil {
				current, inGroup = member, false
				continue
			}
			return nil
		}
		if segment == "prefixItems" || segment == "anyOf" || segment == "allOf" || segment == "oneOf" {
			gi := current.index(segment)
			if gi < 0 {
				return nil
			}
			arr, ok := current.values[gi].(*schemaArray)
			if !ok || i+1 >= len(segments) {
				return nil
			}
			i++
			index, err := strconv.Atoi(unescapeSegment(segments[i]))
			if err != nil || index < 0 || index >= len(arr.items) {
				return nil
			}
			if child, ok := arr.items[index].(*schemaObject); ok {
				current = child
				continue
			}
			return nil
		}
		if segment == "properties" || segment == "$defs" || segment == "definitions" {
			if gi := current.index(segment); gi >= 0 {
				if group, ok := current.values[gi].(*schemaObject); ok {
					current, inGroup = group, true
					continue
				}
			}
			return nil
		}
		if segment == "items" || segment == "additionalProperties" {
			if member := schemaMember(current, segment); member != nil {
				current = member
				continue
			}
			return nil
		}
		return nil
	}
	if inGroup {
		return nil // a pointer ending inside a group names no subschema
	}
	return current
}

func schemaMember(object *schemaObject, name string) *schemaObject {
	mi := object.index(name)
	if mi < 0 {
		return nil
	}
	child, _ := object.values[mi].(*schemaObject)
	return child
}

func unescapeSegment(segment string) string {
	segment = strings.ReplaceAll(segment, "~1", "/")
	return strings.ReplaceAll(segment, "~0", "~")
}

// cycleMembers returns, in discovery order, every node that sits on a
// cycle of the graph kept by keep: a member of a strongly connected
// component of two or more nodes, or a node with an edge to itself.
func cycleMembers(nodes map[*schemaObject]*refNode, order []*schemaObject, keep func(refEdge) bool) []*schemaObject {
	pos := map[*schemaObject]int{}
	for i, object := range order {
		pos[object] = i
	}
	adjacency := make([][]int, len(order))
	selfEdge := make([]bool, len(order))
	for from, object := range order {
		for _, edge := range nodes[object].edges {
			if !keep(edge) {
				continue
			}
			to, seen := pos[edge.to]
			if !seen {
				continue
			}
			adjacency[from] = append(adjacency[from], to)
			if to == from {
				selfEdge[from] = true
			}
		}
	}
	// Iterative Tarjan over the explicit edge lists.
	const unvisited = -1
	num := make([]int, len(order))
	low := make([]int, len(order))
	onStack := make([]bool, len(order))
	for i := range num {
		num[i] = unvisited
	}
	var stack []int
	onCycle := make([]bool, len(order))
	type frame struct{ v, next int }
	var frames []frame
	counter := 0
	for start := range order {
		if num[start] != unvisited {
			continue
		}
		frames = append(frames[:0], frame{v: start})
		for len(frames) != 0 {
			current := &frames[len(frames)-1]
			if current.next == 0 && num[current.v] == unvisited {
				num[current.v], low[current.v] = counter, counter
				counter++
				stack = append(stack, current.v)
				onStack[current.v] = true
			}
			if current.next < len(adjacency[current.v]) {
				successor := adjacency[current.v][current.next]
				current.next++
				if num[successor] == unvisited {
					frames = append(frames, frame{v: successor})
				} else if onStack[successor] && num[successor] < low[current.v] {
					low[current.v] = num[successor]
				}
				continue
			}
			// Finish current.v: fold its lowlink into the parent's and pop
			// the strongly connected component when it closes here.
			frames = frames[:len(frames)-1]
			if low[current.v] == num[current.v] {
				var component []int
				for {
					top := stack[len(stack)-1]
					stack = stack[:len(stack)-1]
					onStack[top] = false
					component = append(component, top)
					if top == current.v {
						break
					}
				}
				if len(component) >= 2 {
					for _, member := range component {
						onCycle[member] = true
					}
				}
			}
			if len(frames) != 0 {
				parent := &frames[len(frames)-1]
				if low[current.v] < low[parent.v] {
					low[parent.v] = low[current.v]
				}
			}
		}
	}
	var members []*schemaObject
	for i, object := range order {
		if onCycle[i] || selfEdge[i] {
			members = append(members, object)
		}
	}
	return members
}

// cycleNodeSet returns every subschema on a cycle of the graph kept by
// requiredOnly (spec/24 N-SC-21). Table GJ passes true: the graph drops
// every property edge entering a non-required property. Table A passes
// false and reports every subschema on any cycle.
func cycleNodeSet(root *schemaObject, requiredOnly bool) map[*schemaObject]bool {
	nodes, order := refGraph(root)
	keep := func(edge refEdge) bool { return true }
	if requiredOnly {
		keep = func(edge refEdge) bool { return edge.ref || !edge.property || edge.required }
	}
	set := map[*schemaObject]bool{}
	for _, object := range cycleMembers(nodes, order, keep) {
		set[object] = true
	}
	return set
}

// schemaHostValidator checks a planned schema against the host profile of
// N-SC-18 (spec/24 §5a). It runs only after planning reported no violation and
// sees the rewritten schema.
type schemaHostValidator struct {
	host   string
	cycle  map[*schemaObject]bool
	issues []SchemaIssue
}

func (v *schemaHostValidator) issue(pointer, keyword, detail string) {
	v.issues = append(v.issues, SchemaIssue{Pointer: pointer, Keyword: keyword, Detail: detail})
}

func (v *schemaHostValidator) walk(object *schemaObject, pointer string, atRoot bool) {
	var children []schemaChild
	anyOfAt := object.index("anyOf") >= 0
	table := hostTables[v.host]
	shapes := shapeTable(SchemaDialectJSONSchema)
	for i, keyword := range object.keys {
		value := object.values[i]
		at := pointer + "/" + escapePointer(keyword)
		if !table[keyword] {
			if v.host != SchemaHostAnthropic || !anyOfAt || !hostAnyOfSiblings[keyword] {
				v.issue(at, keyword, schemaHostNoEquivalent(keyword))
			}
		} else {
			v.hostMember(keyword, value, at)
		}
		if shape, known := shapes[keyword]; known {
			children = append(children, hostShapeChildren(value, shape, at)...)
		}
	}
	v.hostStructural(object, pointer, atRoot, anyOfAt)
	if v.cycle[object] {
		v.issue(pointer, "$ref", schemaHostRecursiveDetail)
	}
	for _, child := range children {
		v.walk(child.node, child.pointer, false)
	}
}

// hostShapeChildren collects the subschemas of a planned keyword value in
// document order.
func hostShapeChildren(value schemaValue, shape schemaShape, at string) []schemaChild {
	var children []schemaChild
	switch value := value.(type) {
	case *schemaObject:
		switch shape {
		case shapeSchemas:
			for i, name := range value.keys {
				if child, ok := value.values[i].(*schemaObject); ok {
					children = append(children, schemaChild{node: child, pointer: at + "/" + escapePointer(name)})
				}
			}
		case shapeSchema, shapeBooleanOrSchema:
			children = append(children, schemaChild{node: value, pointer: at})
		}
	case *schemaArray:
		if shape == shapeSchemaArray {
			for i, item := range value.items {
				if child, ok := item.(*schemaObject); ok {
					children = append(children, schemaChild{node: child, pointer: at + "/" + strconv.Itoa(i)})
				}
			}
		}
	}
	return children
}

// hostMember checks one member against the host profile's table: the
// format value domain, the host scalar domains, the internal $ref rule, and
// the mandatory false of additionalProperties (spec/24 N-SC-19, N-SC-20).
func (v *schemaHostValidator) hostMember(keyword string, value schemaValue, at string) {
	switch keyword {
	case "$ref":
		if s := scalarOf(value); s.isString() && !strings.HasPrefix(s.text, "#") {
			v.issue(at, keyword, schemaHostRefInternalDetail)
		}
	case "format":
		if s := scalarOf(value); !s.isString() || !hostFormatValues[v.host][s.text] {
			v.issue(at, keyword, schemaInvalidValue(keyword))
		}
	case "minItems":
		if v.host == SchemaHostAnthropic {
			if s := scalarOf(value); !s.is('n') || !schemaZeroOrOne(s.raw) {
				v.issue(at, keyword, schemaInvalidValue(keyword))
			}
		}
	case "enum":
		if arr, ok := value.(*schemaArray); ok {
			for _, item := range arr.items {
				if !hostScalarEnum(item) {
					v.issue(at, keyword, schemaInvalidValue(keyword))
					break
				}
			}
		}
	case "const":
		if !hostScalarEnum(value) {
			v.issue(at, keyword, schemaInvalidValue(keyword))
		}
	case "additionalProperties":
		if s := scalarOf(value); !s.is('f') {
			v.issue(at, keyword, schemaInvalidValue(keyword))
		}
	}
}

// schemaZeroOrOne reports whether a number token is an integer>=0 whose
// numeric value is 0 or 1 (spec/24 Table A minItems, §5).
func schemaZeroOrOne(token string) bool {
	if !schemaNonNegativeInteger(token) {
		return false
	}
	digits := strings.TrimPrefix(token, "-")
	integer := digits
	if dot := strings.IndexByte(digits, '.'); dot >= 0 {
		integer = digits[:dot]
	}
	if !strings.ContainsAny(integer, "123456789") {
		return true
	}
	return integer == "1"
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

// hostStructural applies the structural rules of the host profile to one
// subschema, after its members are checked (spec/24 N-SC-19 rules 1–3,
// N-SC-20 rules 1 and 3–5).
func (v *schemaHostValidator) hostStructural(object *schemaObject, pointer string, atRoot, anyOfAt bool) {
	if v.host == SchemaHostAnthropic {
		// Rule 3: one loss for the combination, at the anyOf member
		// position (N-SC-22).
		if anyOfAt {
			for _, keyword := range object.keys {
				if keyword != "anyOf" && hostAnyOfSiblings[keyword] {
					v.issue(pointer+"/anyOf", "anyOf", schemaAnyOfSiblingDetail)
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
				types := make([]map[string]bool, len(members))
				for mi, member := range members {
					if member == nil {
						continue
					}
					types[mi] = hostTypeSet(member)
					// Rule 5: directly held composition keywords in document order.
					for _, keyword := range member.keys {
						if keyword == "$ref" || keyword == "anyOf" || keyword == "allOf" {
							at := pointer + "/allOf/" + strconv.Itoa(mi) + "/" + keyword
							v.issue(at, keyword, schemaAllOfNestedDetail(keyword))
						}
					}
					// Rule 4: directly declared types disjoint from an earlier
					// member's, reported once at the later member.
					if len(types[mi]) == 0 {
						continue
					}
					for _, earlier := range types[:mi] {
						if len(earlier) == 0 {
							continue
						}
						disjoint := true
						for name := range earlier {
							if types[mi][name] {
								disjoint = false
								break
							}
						}
						if disjoint {
							v.issue(pointer+"/allOf/"+strconv.Itoa(mi), "allOf", schemaAllOfConflictDetail)
							break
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
			v.issue(pointer, "additionalProperties", schemaHostAdditionalPropertiesDetail)
		}
		if v.host == SchemaHostOpenAIStrict {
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
							v.issue(pointer+"/properties/"+escapePointer(name), "required", schemaHostRequiredDetail)
						}
					}
				}
			}
		}
	}
	// Table O rule 1: the root is a single-type object and not an anyOf.
	if atRoot && v.host == SchemaHostOpenAIStrict {
		rootObject := false
		if ti := object.index("type"); ti >= 0 {
			if s := scalarOf(object.values[ti]); s.isString() && s.text == "object" {
				rootObject = true
			}
		}
		if anyOfAt {
			rootObject = false
		}
		if !rootObject {
			v.issue("", "type", schemaHostRootDetail)
		}
	}
}
