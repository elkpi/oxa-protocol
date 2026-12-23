package ir

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// Schema dialects and targets of strict-schema encoding (spec/24 §2).
const (
	// SchemaDialectJSONSchema is JSON Schema: the OpenAI faces, Anthropic
	// Messages, Interactions, and Gemini's *JsonSchema members.
	SchemaDialectJSONSchema = "json-schema"
	// SchemaDialectGeminiSchema is the OpenAPI-subset Schema object of Gemini
	// parameters / responseSchema.
	SchemaDialectGeminiSchema = "gemini-schema"
	// SchemaDialectGeminiJSONSchema is the documented JSON Schema subset of
	// Gemini parametersJsonSchema / responseJsonSchema.
	SchemaDialectGeminiJSONSchema = "gemini-json-schema"

	// SchemaTargetJSONSchema selects the Chat Completions, Responses,
	// Anthropic Messages, and Interactions faces.
	SchemaTargetJSONSchema = "json-schema"
	// SchemaTargetGemini selects the Gemini face, which chooses a host.
	SchemaTargetGemini = "gemini"
)

// schemaMaxDepth bounds recursion over a schema (spec/24 N-SC-12).
const schemaMaxDepth = 128

// SchemaSite is one schema carried by a request: its root-relative IR path,
// its text, and the dialect the text was written in (spec/24 §2–§3).
type SchemaSite struct {
	Path   string
	Schema json.RawMessage
	Source string
}

// SchemaIssue is one strict-schema violation. Pointer is relative to the
// schema root; Detail names the keyword and never quotes a schema value
// (spec/24 §8).
type SchemaIssue struct {
	Pointer string
	Keyword string
	Detail  string
}

// SchemaPlan is the outcome of planning one site (spec/24 §7). Without
// issues the schema can be written: Host names the dialect to write it in
// and Schema is the text. With issues the site is refused: Schema is nil and
// Host is empty.
type SchemaPlan struct {
	Host   string
	Schema json.RawMessage
	Issues []SchemaIssue
}

// SchemaLoss turns an issue of the site at sitePath into its loss record
// (spec/24 N-SC-11).
func SchemaLoss(sitePath string, issue SchemaIssue) Loss {
	return Loss{Path: sitePath + issue.Pointer, Field: issue.Keyword, Reason: LossUnsupportedSemantic, Detail: issue.Detail}
}

// RequestSchemaSites lists the schema sites of a request in loss order:
// function tools by index, then the response format (spec/24 §2, §8).
func RequestSchemaSites(req *Request) []SchemaSite {
	if req == nil {
		return nil
	}
	var sites []SchemaSite
	for i := range req.Tools {
		tool := &req.Tools[i]
		if (tool.Type != "" && tool.Type != ToolTypeFunction) || len(tool.InputSchema) == 0 {
			continue
		}
		sites = append(sites, SchemaSite{
			Path:   fmt.Sprintf("tools[%d].input_schema", i),
			Schema: tool.InputSchema,
			Source: ToolSchemaDialect(tool),
		})
	}
	if format := req.Params.ResponseFormat; format != nil && format.Type == ResponseFormatJSONSchema && len(format.Schema) != 0 {
		sites = append(sites, SchemaSite{
			Path:   "params.response_format.schema",
			Schema: format.Schema,
			Source: ResponseSchemaDialect(req),
		})
	}
	return sites
}

// ToolSchemaDialect reports the dialect a function tool's input schema was
// written in (spec/24 N-SC-1).
func ToolSchemaDialect(tool *Tool) string {
	for _, ann := range tool.Native {
		if ann.Source != NativeSourceGoogle || ann.Kind != NativeKindFunctionParameters {
			continue
		}
		var member string
		if json.Unmarshal([]byte(ann.Value), &member) == nil && member == "parameters" {
			return SchemaDialectGeminiSchema
		}
	}
	return SchemaDialectJSONSchema
}

// ResponseSchemaDialect reports the dialect a response format schema was
// written in (spec/24 N-SC-1).
func ResponseSchemaDialect(req *Request) string {
	for _, ann := range req.Native {
		if ann.Source == NativeSourceGoogle && ann.Kind == NativeKindResponseSchema {
			return SchemaDialectGeminiSchema
		}
	}
	return SchemaDialectJSONSchema
}

// ValidateSchemaFallbackName rejects a fallback name the OpenAI faces cannot
// carry: letters, digits, underscores, and dashes, 1 to 64 of them (spec/24
// N-SC-17).
func ValidateSchemaFallbackName(name string) error {
	if name == "" || len(name) > 64 {
		return fmt.Errorf("ir: schema fallback name must be 1 to 64 characters")
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '_', c == '-':
		default:
			return fmt.Errorf("ir: schema fallback name must use letters, digits, underscores, and dashes")
		}
	}
	return nil
}

// PlanSchema prepares one site for a target (spec/24 §7). The error reports
// a structural error of N-SC-12; violations come back in Issues. The host
// check of N-SC-18 is off.
func PlanSchema(site SchemaSite, target string) (SchemaPlan, error) {
	return PlanSchemaHosted(site, target, "")
}

// PlanSchemaHosted is PlanSchema with the host check of N-SC-18: host is
// "" for off, or a SchemaHost profile value checked against the gated
// sites of a json-schema target. The Gemini target ignores host except
// for the default cycle rule of N-SC-21, which both entries apply.
func PlanSchemaHosted(site SchemaSite, target string, host string) (SchemaPlan, error) {
	root, text, err := parseSchemaRoot(site.Schema)
	if err != nil {
		return SchemaPlan{}, err
	}
	geminiSource := site.Source == SchemaDialectGeminiSchema
	switch target {
	case SchemaTargetJSONSchema:
		// N-SC-8: rewrite a Gemini source, then check Table J.
		planner := &schemaPlanner{dialect: SchemaDialectJSONSchema, rewrite: geminiSource}
		planner.walk(root, "", true)
		if len(planner.issues) != 0 {
			return SchemaPlan{Issues: planner.issues}, nil
		}
		// N-SC-18: the host check runs only after planning is clean and
		// sees the rewritten schema.
		if host != "" {
			var cycle map[*schemaObject]bool
			if host == SchemaHostAnthropic {
				cycle = cycleNodeSet(root, false)
			}
			validator := &schemaHostValidator{host: host, cycle: cycle}
			validator.walk(root, "", true)
			if len(validator.issues) != 0 {
				return SchemaPlan{Issues: validator.issues}, nil
			}
		}
		return SchemaPlan{Host: SchemaDialectJSONSchema, Schema: renderSchema(root, text, planner.changed)}, nil
	case SchemaTargetGemini:
		if geminiSource {
			// N-SC-9: the schema came from this host and is written back as is.
			return SchemaPlan{Host: SchemaDialectGeminiSchema, Schema: text}, nil
		}
		// N-SC-21: the Table GJ cycle rule is part of the default check and
		// emits its losses at each cycle subschema's pre-order position.
		preferred := &schemaPlanner{
			dialect: SchemaDialectGeminiJSONSchema,
			rules:   true,
			cycle:   cycleNodeSet(root, true),
		}
		preferred.walk(root, "", true)
		if len(preferred.issues) == 0 {
			return SchemaPlan{Host: SchemaDialectGeminiJSONSchema, Schema: text}, nil
		}
		if root, text, err = parseSchemaRoot(site.Schema); err != nil {
			return SchemaPlan{}, err
		}
		fallback := &schemaPlanner{dialect: SchemaDialectGeminiSchema, upper: true}
		fallback.walk(root, "", true)
		if len(fallback.issues) == 0 {
			return SchemaPlan{Host: SchemaDialectGeminiSchema, Schema: renderSchema(root, text, fallback.changed)}, nil
		}
		return SchemaPlan{Issues: commonIssues(preferred.issues, fallback.issues)}, nil
	}
	return SchemaPlan{}, fmt.Errorf("ir: unsupported schema target %q", target)
}

// StrictOptions configures PlanStrictRequest.
type StrictOptions struct {
	// ResponseFormatNameRequired reports that the target face requires a
	// non-empty response format name: the OpenAI faces (spec/24 N-SC-16).
	ResponseFormatNameRequired bool
	// SchemaFallbackName names an anonymous response format.
	SchemaFallbackName string
	// AnonymousNameLossDetail is the detail of the loss that refuses an
	// anonymous response format. Empty selects
	// AnonymousResponseFormatLossDetail.
	AnonymousNameLossDetail string
	// HostSchema enables the host check of N-SC-18: SchemaHostOpenAIStrict
	// or SchemaHostAnthropic on the face that fixes that profile. Empty,
	// the default, changes nothing above.
	HostSchema string
}

// AnonymousResponseFormatLossDetail is the default detail of the loss that
// refuses an anonymous response format (spec/24 N-SC-16).
const AnonymousResponseFormatLossDetail = "the target face requires a non-empty response format name"

// StrictRequestPlan is the strict-schema plan of a whole request (spec/24
// N-SC-10). Request is the request to encode; Sites holds, in
// RequestSchemaSites order, the host and text planned for each of its sites.
// A refused plan has no Request: Losses then holds the refusals and nothing
// else.
type StrictRequestPlan struct {
	Request *Request
	Sites   []SchemaPlan
	Losses  []Loss
	// toolHosts[i] is the host of tools[i], empty when that tool has no schema.
	toolHosts    []string
	responseHost string
}

// PlanStrictRequest plans every schema site of a request for a target
// (spec/24 §7, §12). A structural error of any site, or a malformed fallback
// name, is returned as the error.
func PlanStrictRequest(req *Request, target string, opts StrictOptions) (StrictRequestPlan, error) {
	if opts.SchemaFallbackName != "" {
		if err := ValidateSchemaFallbackName(opts.SchemaFallbackName); err != nil {
			return StrictRequestPlan{}, err
		}
	}
	sites := RequestSchemaSites(req)
	planned := make([]SchemaPlan, len(sites))
	var losses []Loss
	changed := false
	for i, site := range sites {
		hostCheck := requestSiteHost(req, site, target, opts.HostSchema)
		plan, err := PlanSchemaHosted(site, target, hostCheck)
		if err != nil {
			return StrictRequestPlan{}, fmt.Errorf("%s: %w", site.Path, err)
		}
		planned[i] = plan
		if len(plan.Issues) != 0 {
			for _, issue := range plan.Issues {
				losses = append(losses, SchemaLoss(site.Path, issue))
			}
			continue
		}
		changed = changed || string(plan.Schema) != string(bytes.TrimSpace(site.Schema))
	}
	// N-SC-16: an anonymous format needs a name on the faces that have one.
	format := req.Params.ResponseFormat
	anonymous := opts.ResponseFormatNameRequired && format != nil &&
		format.Type == ResponseFormatJSONSchema && format.Name == ""
	if anonymous && opts.SchemaFallbackName == "" {
		detail := opts.AnonymousNameLossDetail
		if detail == "" {
			detail = AnonymousResponseFormatLossDetail
		}
		losses = append(losses, Loss{
			Path: "params.response_format", Field: "name", Reason: LossUnsupportedSemantic,
			Detail: detail,
		})
	}
	if len(losses) != 0 {
		return StrictRequestPlan{Losses: losses}, nil
	}
	toolHosts, responseHost := schemaHosts(req, sites, planned)
	if !changed && !anonymous {
		return StrictRequestPlan{Request: req, Sites: planned, toolHosts: toolHosts, responseHost: responseHost}, nil
	}
	// The plan never edits the caller's request: rewrite into a shallow copy.
	out := *req
	out.Tools = make([]Tool, len(req.Tools))
	copy(out.Tools, req.Tools)
	for i, site := range sites {
		if tool, ok := toolSiteIndex(site.Path); ok {
			if string(out.Tools[tool].InputSchema) != string(planned[i].Schema) {
				out.Tools[tool].InputSchema = planned[i].Schema
			}
			continue
		}
		copied := *format
		copied.Schema = planned[i].Schema
		out.Params.ResponseFormat = &copied
	}
	if anonymous {
		copied := *format
		if out.Params.ResponseFormat != nil {
			copied = *out.Params.ResponseFormat
		}
		copied.Name = opts.SchemaFallbackName
		out.Params.ResponseFormat = &copied
	}
	return StrictRequestPlan{Request: &out, Sites: planned, toolHosts: toolHosts, responseHost: responseHost}, nil
}

func schemaHosts(req *Request, sites []SchemaSite, planned []SchemaPlan) ([]string, string) {
	hosts := make([]string, len(req.Tools))
	response := ""
	for i, site := range sites {
		if i >= len(planned) {
			continue
		}
		if tool, ok := toolSiteIndex(site.Path); ok && tool < len(hosts) {
			hosts[tool] = planned[i].Host
			continue
		}
		if site.Path == "params.response_format.schema" {
			response = planned[i].Host
		}
	}
	return hosts, response
}

// toolSiteIndex maps "tools[i].input_schema" back to i.
func toolSiteIndex(path string) (int, bool) {
	var index int
	if n, _ := fmt.Sscanf(path, "tools[%d].input_schema", &index); n == 1 {
		return index, true
	}
	return 0, false
}

// ToolHost returns the host dialect planned for tools[index].input_schema,
// or "" when that tool carries no schema site.
func (p StrictRequestPlan) ToolHost(index int) string {
	if index >= 0 && index < len(p.toolHosts) {
		return p.toolHosts[index]
	}
	return ""
}

// ResponseFormatHost returns the host dialect planned for the response format
// schema, or "" when the request carries none.
func (p StrictRequestPlan) ResponseFormatHost() string {
	return p.responseHost
}

// requestSiteHost applies the gate of N-SC-18 to one site: an OpenAI
// profile checks a site only when its strict flag is true, and the
// Anthropic profile checks the response-format site unconditionally and a
// tool only when its strict flag is true. A site that fails the gate,
// a Gemini target, and an empty profile all keep the check off.
func requestSiteHost(req *Request, site SchemaSite, target, profile string) string {
	if target != SchemaTargetJSONSchema || profile == "" {
		return ""
	}
	if site.Path == "params.response_format.schema" {
		if profile == SchemaHostAnthropic {
			return profile
		}
		if format := req.Params.ResponseFormat; format != nil && format.Strict != nil && *format.Strict {
			return profile
		}
		return ""
	}
	if tool, ok := toolSiteIndex(site.Path); ok && tool < len(req.Tools) {
		if strict := req.Tools[tool].Strict; strict != nil && *strict {
			return profile
		}
	}
	return ""
}
