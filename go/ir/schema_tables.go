package ir

import (
	"strconv"
	"strings"
)

// The fixed detail texts of schema issues (spec/23 §8). They name a keyword
// and never quote a schema value.
const (
	schemaTypeUnspecifiedDetail = "schema type TYPE_UNSPECIFIED is not a usable type"
	schemaNullableDetail        = `schema keyword "nullable" requires a single sibling type`
	schemaRefSiblingDetail      = `schema keyword "$ref" cannot be combined with sibling keywords`
	schemaDefsRootDetail        = `schema keyword "$defs" is only allowed at the schema root`
)

func schemaNoEquivalent(keyword string) string {
	return "schema keyword \"" + keyword + "\" has no verified equivalent on the target schema dialect"
}

func schemaInvalidValue(keyword string) string {
	return "schema keyword \"" + keyword + "\" has an invalid value"
}

func schemaNotObject(keyword string) string {
	return "schema keyword \"" + keyword + "\" requires a JSON object schema"
}

var schemaTypeNames = map[string]bool{
	"string": true, "number": true, "integer": true, "boolean": true,
	"array": true, "object": true, "null": true,
}

// schemaIntegerKeywords are the Table G members that may arrive as integer
// text (spec/23 R4).
var schemaIntegerKeywords = map[string]bool{
	"maxItems": true, "minItems": true, "minProperties": true, "maxProperties": true,
	"minLength": true, "maxLength": true,
}

type schemaShape int

const (
	shapeAny schemaShape = iota
	shapeString
	shapeBoolean
	shapeNumber
	shapePositiveNumber
	shapeInteger
	shapeArray
	shapeStringArray
	shapeNonEmptyStringArray
	shapeStringMapArrays
	shapeEnum
	shapeEnumScalars
	shapeType
	shapeTypeUpper
	shapeSchema
	shapeBooleanOrSchema
	shapeSchemas
	shapeSchemaArray
)

// shapeJSONSchema is Table J (spec/23 N-SC-4).
var shapeJSONSchema = map[string]schemaShape{
	"$id": shapeString, "$schema": shapeString, "$ref": shapeString, "$anchor": shapeString,
	"$dynamicRef": shapeString, "$dynamicAnchor": shapeString, "$comment": shapeString,
	"$defs": shapeSchemas, "definitions": shapeSchemas,

	"items": shapeSchema, "contains": shapeSchema, "propertyNames": shapeSchema,
	"unevaluatedItems": shapeSchema, "unevaluatedProperties": shapeSchema,
	"not": shapeSchema, "if": shapeSchema, "then": shapeSchema, "else": shapeSchema,
	"contentSchema": shapeSchema, "additionalProperties": shapeBooleanOrSchema,
	"properties": shapeSchemas, "patternProperties": shapeSchemas, "dependentSchemas": shapeSchemas,
	"prefixItems": shapeSchemaArray, "allOf": shapeSchemaArray, "anyOf": shapeSchemaArray, "oneOf": shapeSchemaArray,

	"type": shapeType, "const": shapeAny, "enum": shapeEnum, "multipleOf": shapePositiveNumber,
	"maximum": shapeNumber, "minimum": shapeNumber, "exclusiveMaximum": shapeNumber, "exclusiveMinimum": shapeNumber,
	"maxLength": shapeInteger, "minLength": shapeInteger, "maxItems": shapeInteger, "minItems": shapeInteger,
	"maxContains": shapeInteger, "minContains": shapeInteger, "maxProperties": shapeInteger, "minProperties": shapeInteger,
	"pattern": shapeString, "uniqueItems": shapeBoolean,
	"required": shapeNonEmptyStringArray, "dependentRequired": shapeStringMapArrays,

	"title": shapeString, "description": shapeString, "format": shapeString,
	"contentEncoding": shapeString, "contentMediaType": shapeString, "default": shapeAny,
	"deprecated": shapeBoolean, "readOnly": shapeBoolean, "writeOnly": shapeBoolean, "examples": shapeArray,
}

// shapeGeminiSchema is Table G (spec/23 N-SC-5). A type reaches this table
// after R1, so it is the single uppercase name the host documents.
var shapeGeminiSchema = map[string]schemaShape{
	"type": shapeTypeUpper, "format": shapeString, "title": shapeString, "description": shapeString,
	"pattern": shapeString, "nullable": shapeBoolean, "enum": shapeStringArray, "items": shapeSchema,
	"maxItems": shapeInteger, "minItems": shapeInteger, "minProperties": shapeInteger, "maxProperties": shapeInteger,
	"maxLength": shapeInteger, "minLength": shapeInteger, "properties": shapeSchemas,
	"required": shapeNonEmptyStringArray, "minimum": shapeNumber, "maximum": shapeNumber,
	"example": shapeAny, "default": shapeAny, "anyOf": shapeSchemaArray, "propertyOrdering": shapeStringArray,
}

// shapeGeminiJSONSchema is Table GJ (spec/23 N-SC-6): a fixed keyword list
// whose shapes follow Table J, with enum limited to strings and numbers.
var shapeGeminiJSONSchema = func() map[string]schemaShape {
	table := make(map[string]schemaShape, 22)
	for _, keyword := range []string{
		"$id", "$defs", "$ref", "$anchor", "type", "format", "title", "description",
		"items", "prefixItems", "minItems", "maxItems", "minimum", "maximum", "anyOf", "oneOf",
		"properties", "additionalProperties", "required",
	} {
		table[keyword] = shapeJSONSchema[keyword]
	}
	table["enum"] = shapeEnumScalars
	table["propertyOrdering"] = shapeStringArray
	return table
}()

// shapeTable selects the keyword table of a target host dialect.
func shapeTable(dialect string) map[string]schemaShape {
	switch dialect {
	case SchemaDialectGeminiSchema:
		return shapeGeminiSchema
	case SchemaDialectGeminiJSONSchema:
		return shapeGeminiJSONSchema
	}
	return shapeJSONSchema
}

// schemaTypeNameSpelled reports whether text is a usable type name spelled
// as dialect writes it (spec/23 §5–§6).
func schemaTypeNameSpelled(text, dialect string) bool {
	if dialect == SchemaDialectGeminiSchema {
		return text == strings.ToUpper(text) && schemaTypeNames[strings.ToLower(text)]
	}
	return schemaTypeNames[text]
}

// schemaIntegerText reports whether text is the digits of a non-negative
// integer (spec/23 R4).
func schemaIntegerText(text string) bool {
	// A JSON integer token: 0 or a digit string without a leading zero.
	if text == "" || (len(text) > 1 && text[0] == '0') {
		return false
	}
	for i := 0; i < len(text); i++ {
		if text[i] < '0' || text[i] > '9' {
			return false
		}
	}
	return true
}

// schemaNonNegativeInteger reports whether a number token is an integer that
// is not negative (spec/23 §5): no exponent, an all-zero fraction part, and
// a value that is not below zero.
func schemaNonNegativeInteger(token string) bool {
	negative := strings.HasPrefix(token, "-")
	digits := strings.TrimPrefix(token, "-")
	if strings.ContainsAny(digits, "eE") {
		return false
	}
	integer, fraction := digits, ""
	if dot := strings.IndexByte(digits, '.'); dot >= 0 {
		integer, fraction = digits[:dot], digits[dot+1:]
	}
	return integer != "" && !strings.ContainsAny(fraction, "123456789") &&
		(!negative || !strings.ContainsAny(integer, "123456789"))
}

// schemaPositive reports whether a number token is greater than zero.
func schemaPositive(token string) bool {
	// Judge the significand. 0e1 is zero; 1e-3 and 1e400 are positive.
	if strings.HasPrefix(token, "-") {
		return false
	}
	significand := token
	if i := strings.IndexAny(token, "eE"); i >= 0 {
		significand = token[:i]
	}
	return strings.ContainsAny(significand, "123456789")
}

// checkShape validates one member's value against its shape and returns the
// subschemas it holds for the walk to continue into.
func (p *schemaPlanner) checkShape(value schemaValue, shape schemaShape, at, keyword string) []schemaChild {
	invalid := func() {
		p.issue(at, keyword, schemaInvalidValue(keyword))
	}
	switch value := value.(type) {
	case *schemaObject:
		switch shape {
		case shapeAny:
			return nil
		case shapeSchemas:
			var children []schemaChild
			for i, name := range value.keys {
				atChild := at + "/" + escapePointer(name)
				if child, ok := value.values[i].(*schemaObject); ok {
					children = append(children, schemaChild{node: child, pointer: atChild})
				} else {
					p.issue(atChild, keyword, schemaNotObject(keyword))
				}
			}
			return children
		case shapeStringMapArrays:
			for i, name := range value.keys {
				atChild := at + "/" + escapePointer(name)
				list, isList := value.values[i].(*schemaArray)
				if !isList || len(list.items) == 0 {
					p.issue(atChild, keyword, schemaInvalidValue(keyword))
					continue
				}
				for _, item := range list.items {
					if !scalarOf(item).isString() {
						p.issue(atChild, keyword, schemaInvalidValue(keyword))
						break
					}
				}
			}
			return nil
		case shapeSchema, shapeBooleanOrSchema:
			return []schemaChild{{node: value, pointer: at}}
		}
		invalid()
		return nil
	case *schemaArray:
		switch shape {
		case shapeAny, shapeArray, shapeEnum:
			return nil
		case shapeStringArray, shapeNonEmptyStringArray, shapeEnumScalars:
			if shape == shapeNonEmptyStringArray && len(value.items) == 0 {
				invalid()
				return nil
			}
			for _, item := range value.items {
				scalar := scalarOf(item)
				if scalar.isString() || (shape == shapeEnumScalars && scalar.is('n')) {
					continue
				}
				invalid()
				break
			}
			return nil
		case shapeType:
			// A JSON Schema type array: at least one name, each spelled lowercase.
			if len(value.items) == 0 {
				invalid()
				return nil
			}
			for _, item := range value.items {
				scalar := scalarOf(item)
				switch {
				case scalar.isString() && strings.EqualFold(scalar.text, "type_unspecified"):
					p.issue(at, keyword, schemaTypeUnspecifiedDetail)
				case !scalar.isString() || !schemaTypeNames[scalar.text]:
					invalid()
				}
			}
			return nil
		case shapeSchemaArray:
			var children []schemaChild
			for i, item := range value.items {
				atItem := at + "/" + strconv.Itoa(i)
				if child, ok := item.(*schemaObject); ok {
					children = append(children, schemaChild{node: child, pointer: atItem})
				} else {
					p.issue(atItem, keyword, schemaNotObject(keyword))
				}
			}
			return children
		}
		invalid()
		return nil
	}
	scalar := scalarOf(value)
	switch shape {
	case shapeAny:
	case shapeString:
		if !scalar.isString() {
			invalid()
		}
	case shapeBoolean, shapeBooleanOrSchema:
		// additionalProperties is a boolean or a schema; the object case
		// returned above.
		if !scalar.is('t') && !scalar.is('f') {
			invalid()
		}
	case shapeNumber:
		if !scalar.is('n') {
			invalid()
		}
	case shapePositiveNumber:
		if !scalar.is('n') || !schemaPositive(scalar.raw) {
			invalid()
		}
	case shapeInteger:
		if !scalar.is('n') || !schemaNonNegativeInteger(scalar.raw) {
			invalid()
		}
	case shapeType, shapeTypeUpper:
		if scalar.isString() && strings.EqualFold(scalar.text, "type_unspecified") {
			p.issue(at, keyword, schemaTypeUnspecifiedDetail)
			break
		}
		if !scalar.isString() || !schemaTypeNameSpelled(scalar.text, p.dialect) {
			invalid()
		}
	case shapeSchemas, shapeSchema, shapeSchemaArray:
		// A schema position that holds a scalar (N-SC-7).
		p.issue(at, keyword, schemaNotObject(keyword))
	case shapeEnum, shapeEnumScalars, shapeStringMapArrays, shapeArray, shapeStringArray,
		shapeNonEmptyStringArray:
		invalid()
	}
	return nil
}
