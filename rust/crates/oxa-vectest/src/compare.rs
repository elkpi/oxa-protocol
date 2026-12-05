//! The normative comparison rules of vectors/README.md:
//!
//! 1. structural JSON equality (key order irrelevant, arrays ordered,
//!    strings exact);
//! 2. integers stay integers — `1` does not match `1.0` (spec/01 INV-7);
//! 3. raw-JSON strings are JSON strings, so rule 1 covers them exactly;
//! 4. losses compare as unordered sets keyed on `(path, field, reason)`.

use std::collections::HashMap;

use serde_json::Value;

use crate::load::LossRecord;

/// Structural JSON equality with integer type fidelity (rules 1–3). Returns
/// `Err` with a path describing the first difference.
pub fn compare_json(expected: &Value, actual: &Value) -> Result<(), String> {
    equal_json(expected, actual, String::new())
        .map_err(|path| format!("structural mismatch at {path}"))
}

fn equal_json(expected: &Value, actual: &Value, path: String) -> Result<(), String> {
    match (expected, actual) {
        (Value::Object(expected), Value::Object(actual)) => {
            for (key, value) in expected {
                let Some(other) = actual.get(key) else {
                    return Err(format!("{path}.{key}: missing in actual"));
                };
                if key == "specVersion" && is_compatible_spec_version(value, other) {
                    continue;
                }
                equal_json(value, other, format!("{path}.{key}"))?;
            }
            for key in actual.keys() {
                if !expected.contains_key(key) {
                    return Err(format!("{path}.{key}: unexpected in actual"));
                }
            }
            Ok(())
        }
        (Value::Array(expected), Value::Array(actual)) => {
            if expected.len() != actual.len() {
                return Err(format!(
                    "{path}: expected {} elements, got {}",
                    expected.len(),
                    actual.len()
                ));
            }
            for (index, (expected, actual)) in expected.iter().zip(actual.iter()).enumerate() {
                equal_json(expected, actual, format!("{path}[{index}]"))?;
            }
            Ok(())
        }
        (Value::Number(expected), Value::Number(actual)) => {
            let expected_text = expected.to_string();
            let actual_text = actual.to_string();
            let expected_float = expected_text.contains(['.', 'e', 'E']);
            let actual_float = actual_text.contains(['.', 'e', 'E']);
            if expected_float != actual_float {
                return Err(format!("{path}: integer/float type mismatch (INV-7)"));
            }
            // Decimals compare by exact value (rule 2, "numerically"), not by
            // binary float. `arbitrary_precision` keeps each token verbatim, so
            // normalized decimal identity both accepts equivalent spellings
            // (10.0 == 1e+01) and catches within-range rounding. A malformed
            // token fails outright instead of degrading the comparison. The
            // path is attached here so the message matches every other branch.
            let equal = if expected_float {
                let expected_id =
                    decimal_identity(&expected_text).map_err(|e| format!("{path}: {e}"))?;
                let actual_id =
                    decimal_identity(&actual_text).map_err(|e| format!("{path}: {e}"))?;
                expected_id == actual_id
            } else {
                decimal_identity(&expected_text).map_err(|e| format!("{path}: {e}"))?;
                decimal_identity(&actual_text).map_err(|e| format!("{path}: {e}"))?;
                expected_text == actual_text
            };
            if equal {
                Ok(())
            } else {
                Err(format!(
                    "{path}: number differs: expected {expected}, got {actual}"
                ))
            }
        }
        (Value::String(expected), Value::String(actual)) => {
            if expected == actual {
                Ok(())
            } else {
                Err(format!(
                    "{path}: string differs: expected {expected:?}, got {actual:?}"
                ))
            }
        }
        (Value::Bool(expected), Value::Bool(actual)) => {
            if expected == actual {
                Ok(())
            } else {
                Err(format!(
                    "{path}: bool differs: expected {expected}, got {actual}"
                ))
            }
        }
        (Value::Null, Value::Null) => Ok(()),
        _ => Err(format!(
            "{path}: expected {}, got {}",
            type_name(expected),
            type_name(actual)
        )),
    }
}

/// Largest exponent magnitude the decimal-identity normalization accepts. It
/// is `10^18 - 1`, the range of a default Python `decimal` context, and small
/// enough that `fraction.len() - exponent` cannot overflow `i64`. Tokens beyond
/// it are rejected rather than compared through a rounded double.
const MAX_EXPONENT_MAGNITUDE: i64 = 999_999_999_999_999_999;

/// Normalized decimal identity of a JSON number token: sign, significant
/// digits with leading/trailing zeros removed, and a decimal exponent. Two
/// tokens with the same identity denote the same exact value regardless of
/// spelling (`10.0`, `1e+01`, `1.50` vs `1.5`). Malformed tokens fail the
/// comparison rather than silently degrading to verbatim equality — the same
/// rule the TypeScript harness enforces.
fn decimal_identity(token: &str) -> Result<String, String> {
    let bytes = token.as_bytes();
    let mut i = 0usize;
    let negative = bytes.get(i) == Some(&b'-');
    if negative {
        i += 1;
    }
    let int_start = i;
    while i < bytes.len() && bytes[i].is_ascii_digit() {
        i += 1;
    }
    if i == int_start || (i - int_start > 1 && bytes[int_start] == b'0') {
        return Err(format!("invalid JSON number token {token}"));
    }
    let int_part = &token[int_start..i];
    let mut fraction = "";
    if bytes.get(i) == Some(&b'.') {
        i += 1;
        let frac_start = i;
        while i < bytes.len() && bytes[i].is_ascii_digit() {
            i += 1;
        }
        if i == frac_start {
            return Err(format!("invalid JSON number token {token}"));
        }
        fraction = &token[frac_start..i];
    }
    let mut digits = format!("{int_part}{fraction}");
    digits = digits.trim_start_matches('0').to_string();
    // Validate the exponent grammar separately from its value so the whole token
    // is known well-formed before the zero shortcut runs: a malformed exponent
    // (0e, 0.0e+, 0.0.5) must be rejected, not read as zero.
    let mut exp_text: Option<&str> = None;
    let mut exp_negative = false;
    if matches!(bytes.get(i), Some(&b'e') | Some(&b'E')) {
        i += 1;
        match bytes.get(i) {
            Some(&b'+') => i += 1,
            Some(&b'-') => {
                exp_negative = true;
                i += 1;
            }
            _ => {}
        }
        let exp_start = i;
        while i < bytes.len() && bytes[i].is_ascii_digit() {
            i += 1;
        }
        if i == exp_start {
            return Err(format!("invalid JSON number token {token}"));
        }
        exp_text = Some(&token[exp_start..i]);
    }
    if i != bytes.len() {
        return Err(format!("invalid JSON number token {token}"));
    }
    // Zero equals any spelling of zero, however large the exponent (rule 2),
    // checked after the grammar is validated and before the exponent is
    // converted to i64, so an absurd exponent on a zero mantissa is fine.
    if digits.is_empty() {
        return Ok("+0e0".to_string());
    }
    let mut exponent: i64 = 0;
    if let Some(text) = exp_text {
        exponent = text
            .parse::<i64>()
            .map_err(|_| format!("invalid JSON number token {token}"))?;
        // Reject exponents a double-scoped harness cannot hold exactly. This
        // also keeps `scale = fraction.len() - exponent` inside i64 (a token
        // like `1.5e-9223372036854775807` used to overflow and panic).
        if exponent > MAX_EXPONENT_MAGNITUDE {
            return Err(format!("invalid JSON number token {token}"));
        }
        if exp_negative {
            exponent = -exponent;
        }
    }
    let mut scale = fraction.len() as i64 - exponent;
    while digits.ends_with('0') {
        digits.pop();
        scale -= 1;
    }
    let sign = if negative { "-" } else { "+" };
    Ok(format!("{sign}{digits}e{scale}"))
}

fn is_compatible_spec_version(expected: &Value, actual: &Value) -> bool {
    let (Value::String(expected), Value::String(actual)) = (expected, actual) else {
        return false;
    };
    expected == actual
        || matches!(
            (expected.as_str(), actual.as_str()),
            ("0.1.0", "0.2.0")
                | ("0.2.0", "0.1.0")
                | ("0.1.0", "0.3.0")
                | ("0.3.0", "0.1.0")
                | ("0.2.0", "0.3.0")
                | ("0.3.0", "0.2.0")
        )
}

fn type_name(value: &Value) -> &'static str {
    match value {
        Value::Null => "null",
        Value::Bool(_) => "bool",
        Value::Number(_) => "number",
        Value::String(_) => "string",
        Value::Array(_) => "array",
        Value::Object(_) => "object",
    }
}

/// Unordered-set comparison keyed on `(path, field, reason)` (rule 4); every
/// expected loss must be reported and every reported loss must be expected,
/// counted as a multiset.
pub fn compare_losses(expected: &[LossRecord], reported: &[LossRecord]) -> Result<(), String> {
    fn counts(list: &[LossRecord]) -> HashMap<(&str, &str, &str), usize> {
        let mut map = HashMap::new();
        for loss in list {
            *map.entry((
                loss.path.as_str(),
                loss.field.as_str(),
                loss.reason.as_str(),
            ))
            .or_insert(0) += 1;
        }
        map
    }
    let (expected, reported) = (counts(expected), counts(reported));
    let mut problems: Vec<String> = Vec::new();
    for (key, count) in &expected {
        if reported.get(key).copied().unwrap_or(0) < *count {
            problems.push(format!(
                "expected loss not reported (or reported fewer times): path={:?} field={:?} reason={:?}",
                key.0, key.1, key.2
            ));
        }
    }
    for (key, count) in &reported {
        if expected.get(key).copied().unwrap_or(0) < *count {
            problems.push(format!(
                "unexpected loss reported: path={:?} field={:?} reason={:?}",
                key.0, key.1, key.2
            ));
        }
    }
    if problems.is_empty() {
        Ok(())
    } else {
        Err(problems.join("; "))
    }
}
