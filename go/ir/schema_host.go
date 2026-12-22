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

// checkRefCycles reports one `$ref` issue per subschema on a cycle, in
// pre-order (spec/24 N-SC-21, N-SC-22). Table GJ passes requiredOnly: the
// graph drops every property edge entering a non-required property, so a
// cycle that keeps such an edge on every closure survives nowhere and is
// allowed. Table A passes false and reports the full graph.
func checkRefCycles(root *schemaObject, requiredOnly bool) []SchemaIssue {
	nodes, order := refGraph(root)
	keep := func(edge refEdge) bool { return true }
	if requiredOnly {
		keep = func(edge refEdge) bool { return edge.ref || !edge.property || edge.required }
	}
	var issues []SchemaIssue
	for _, object := range cycleMembers(nodes, order, keep) {
		keyword := "$ref"
		detail := schemaHostRecursiveDetail
		if requiredOnly {
			detail = schemaCyclicRequiredDetail
		}
		issues = append(issues, SchemaIssue{Pointer: nodes[object].pointer, Keyword: keyword, Detail: detail})
	}
	return issues
}
