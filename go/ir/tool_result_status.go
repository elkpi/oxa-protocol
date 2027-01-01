package ir

import "fmt"

// validateToolResultStatus reports a structural error when a ToolResultBlock
// status is not a lifecycle value or contradicts IsError (spec/01 INV-3a,
// since 4.5.0). An empty status is the unstated default.
func validateToolResultStatus(status string, isError bool) error {
	switch status {
	case "":
		return nil
	case ToolResultStatusFailed:
		if !isError {
			return fmt.Errorf("ir: tool_result status %q implies is_error", status)
		}
	case ToolResultStatusRunning, ToolResultStatusCompleted:
		if isError {
			return fmt.Errorf("ir: tool_result status %q conflicts with is_error", status)
		}
	default:
		return fmt.Errorf("ir: invalid tool_result status %q", status)
	}
	return nil
}

// validateCustomToolResultStatus reports a structural error when a
// CustomToolResultBlock status is not a lifecycle value (spec/13 §2). The
// type has no is_error field, so no consistency check applies.
func validateCustomToolResultStatus(status string) error {
	switch status {
	case "", ToolResultStatusRunning, ToolResultStatusCompleted, ToolResultStatusFailed:
		return nil
	}
	return fmt.Errorf("ir: invalid custom_tool_result status %q", status)
}

// ValidateAsyncToolPairing enforces the INV-3a pairing rules (open-call
// tracking, late results, closed-then-again) for histories that carry async
// tool-result statuses. Histories without any status keep the faces' existing
// plain-history behavior (spec/01 INV-3a).
func ValidateAsyncToolPairing(req *Request) error {
	if req == nil {
		return nil
	}
	for _, m := range req.Messages {
		for _, b := range m.Content {
			switch v := b.(type) {
			case ToolResultBlock:
				if v.Status != "" {
					return validateToolPairs(req)
				}
			case CustomToolResultBlock:
				if v.Status != "" {
					return validateToolPairs(req)
				}
			}
		}
	}
	return nil
}

// HasRunningToolResults reports whether any request tool result carries the
// async running marker (spec/01 INV-3a). Only Anthropic Messages can carry
// that marker; every other target face refuses such a request structurally
// (spec/12 N-AN-24).
func HasRunningToolResults(req *Request) bool {
	if req == nil {
		return false
	}
	for _, m := range req.Messages {
		for _, b := range m.Content {
			switch v := b.(type) {
			case ToolResultBlock:
				if v.Status == ToolResultStatusRunning {
					return true
				}
			case CustomToolResultBlock:
				if v.Status == ToolResultStatusRunning {
					return true
				}
			}
		}
	}
	return false
}
