//! Mirrors go/internal/vectest/compare_test.go: the normative comparison
//! rules of vectors/README.md.

use oxa_vectest::{LossRecord, compare_json, compare_losses};
use serde_json::Value;

fn value(s: &str) -> Value {
    serde_json::from_str(s).expect("test JSON must parse")
}

fn loss(path: &str, field: &str, reason: &str, detail: &str) -> LossRecord {
    LossRecord {
        path: path.to_string(),
        field: field.to_string(),
        reason: reason.to_string(),
        detail: detail.to_string(),
    }
}

#[test]
fn compare_json_cases() {
    let cases: &[(&str, &str, &str, bool)] = &[
        (
            "key order irrelevant",
            r#"{"a":1,"b":2}"#,
            r#"{"b":2,"a":1}"#,
            true,
        ),
        ("nested arrays ordered", "[1,[2,3]]", "[1,[3,2]]", false),
        (
            "strings exact",
            r#"{"t":"a\nb"}"#,
            r#"{"t":"a\nb "}"#,
            false,
        ),
        (
            "integers stay integers",
            r#"{"n":1}"#,
            r#"{"n":1.0}"#,
            false,
        ),
        (
            "floats equal numerically",
            r#"{"n":0.5}"#,
            r#"{"n":0.50}"#,
            true,
        ),
        ("float vs int unequal", r#"{"n":1.5}"#, r#"{"n":2}"#, false),
        ("missing key", r#"{"a":1}"#, r#"{"a":1,"b":2}"#, false),
        ("extra key", r#"{"a":1,"b":2}"#, r#"{"a":1}"#, false),
    ];
    for (name, expected, actual, equal) in cases {
        let result = compare_json(&value(expected), &value(actual));
        assert_eq!(result.is_ok(), *equal, "{name}: {result:?}");
    }
}

#[test]
fn compare_json_detects_within_range_precision_loss() {
    // A long decimal must not match its double-rounded spelling.
    let expected = value(r#"{"maximum":0.12345678901234567890123456789}"#);
    let rounded = value(r#"{"maximum":0.12345678901234568}"#);
    assert!(
        compare_json(&expected, &rounded).is_err(),
        "precision loss must fail comparison"
    );
    // Equivalent spellings of the same exact value stay equal.
    assert!(compare_json(&value(r#"{"n":10.0}"#), &value(r#"{"n":1e+01}"#)).is_ok());
    assert!(compare_json(&expected, &expected).is_ok());
}

#[test]
fn compare_json_rejects_exponents_it_cannot_hold_exactly() {
    // Matches the TypeScript harness and C++ (which reports an unparseable raw
    // token): an exponent magnitude above 10^18 - 1 is rejected, not compared
    // through a rounded double. This also pins a former i64 overflow panic on
    // `fraction.len() - exponent` for a token like 1.5e-9223372036854775807.
    fn number(token: &str) -> Value {
        Value::Number(serde_json::Number::from_string_unchecked(token.into()))
    }
    for token in [
        "1e1000000000000000000",
        "1e-1000000000000000000",
        "1.5e-9223372036854775807",
    ] {
        let err = compare_json(&number(token), &number(token)).unwrap_err();
        assert!(err.contains("invalid JSON number token"), "{token}: {err}");
    }
    // At the bound the value still compares exactly.
    assert!(
        compare_json(
            &number("1e999999999999999999"),
            &number("1e999999999999999999")
        )
        .is_ok()
    );
    // Beyond 2^53 but well inside the bound: exact, so two neighbours differ.
    assert!(compare_json(&number("1e9007199254740993"), &number("1e9007199254740992")).is_err());
}

#[test]
fn compare_json_accepts_signed_integer_zero() {
    let negative = Value::Number(serde_json::Number::from_string_unchecked("-0".into()));
    let positive = Value::Number(serde_json::Number::from_string_unchecked("0".into()));
    assert!(compare_json(&negative, &positive).is_ok());
    assert!(compare_json(&positive, &negative).is_ok());
    assert!(compare_json(&negative, &value("0.0")).is_err());
}

#[test]
fn compare_json_accepts_zero_at_any_exponent() {
    // Zero equals any spelling of zero, however large the exponent (rule 2) —
    // checked before the exponent bound, matching C++ and TypeScript.
    fn number(token: &str) -> Value {
        Value::Number(serde_json::Number::from_string_unchecked(token.into()))
    }
    for (a, b) in [
        ("0.0e-9223372036854775807", "0.0e-9223372036854775806"),
        ("0e9999999999999999999999", "0.0"),
        ("0.0e-9223372036854775807", "0e9999999999999999999999"),
    ] {
        assert!(compare_json(&number(a), &number(b)).is_ok(), "{a} vs {b}");
    }
}

#[test]
fn compare_json_rejects_malformed_zero_tokens() {
    // A malformed exponent or extra characters must not be read as zero: the
    // whole token grammar is validated before the zero shortcut runs.
    fn number(token: &str) -> Value {
        Value::Number(serde_json::Number::from_string_unchecked(token.into()))
    }
    for token in ["0e", "0.0e+", "0.0.5", "0e-", "0.", "0.e1", "00.0", "-01.0"] {
        let err = compare_json(&number(token), &number("0.0")).unwrap_err();
        assert!(err.contains("invalid JSON number token"), "{token}: {err}");
    }
}

#[test]
fn compare_json_rejects_malformed_integer_tokens() {
    for token in ["00", "-00", "01", "1x", "-", ""] {
        let number = Value::Number(serde_json::Number::from_string_unchecked(token.into()));
        let error = compare_json(&number, &number).unwrap_err();
        assert!(
            error.contains("invalid JSON number token"),
            "{token}: {error}"
        );
    }
}

#[test]
fn compare_json_fails_on_malformed_number_tokens() {
    // serde_json's arbitrary_precision stores Number tokens verbatim, so a
    // Number can hold a token the decimal-identity grammar cannot parse (built
    // here via from_string_unchecked). It must fail the comparison instead of
    // degrading to float equality, and the failure must name the JSON path of
    // the offending leaf like every other comparison error.
    fn number(token: &str) -> serde_json::Value {
        serde_json::Value::Number(serde_json::Number::from_string_unchecked(token.to_string()))
    }
    fn nested(n: serde_json::Value) -> serde_json::Value {
        let mut inner = serde_json::Map::new();
        inner.insert("n".to_string(), n);
        let mut outer = serde_json::Map::new();
        outer.insert("nested".to_string(), serde_json::Value::Object(inner));
        serde_json::Value::Object(outer)
    }

    // Malformed on the expected side.
    let err = compare_json(&nested(number("1.5.0.5")), &nested(number("1.5"))).unwrap_err();
    assert_eq!(
        err,
        "structural mismatch at .nested.n: invalid JSON number token 1.5.0.5"
    );
    // Malformed on the actual side reports the same path.
    let err = compare_json(&nested(number("1.5")), &nested(number("1.5.0.5"))).unwrap_err();
    assert_eq!(
        err,
        "structural mismatch at .nested.n: invalid JSON number token 1.5.0.5"
    );
}

#[test]
fn compare_json_accepts_transitional_spec_versions() {
    let cases = [
        ("0.1.0", "0.2.0"),
        ("0.2.0", "0.1.0"),
        ("0.1.0", "0.1.0"),
        ("0.2.0", "0.2.0"),
        ("0.3.0", "0.2.0"),
        ("0.3.0", "0.1.0"),
    ];
    for (expected_version, actual_version) in cases {
        let expected = value(&format!(r#"{{"specVersion":"{expected_version}"}}"#));
        let actual = value(&format!(r#"{{"specVersion":"{actual_version}"}}"#));
        compare_json(&expected, &actual).expect("0.1.0 and 0.2.0 are transitional equivalents");
    }
    assert!(
        compare_json(
            &value(r#"{"specVersion":"0.3.0"}"#),
            &value(r#"{"specVersion":"9.9.9"}"#)
        )
        .is_err()
    );
}

#[test]
fn mismatch_message_carries_the_first_difference_path() {
    let err = compare_json(
        &value(r#"{"a":{"b":[1,2]}}"#),
        &value(r#"{"a":{"b":[1,3]}}"#),
    )
    .expect_err("must differ");
    assert!(err.contains(".a.b[1]"), "path in message: {err}");
}

#[test]
fn compare_losses_as_unordered_set() {
    let expected = vec![
        loss("b", "y", "unmapped-value", "d1"),
        loss("a", "x", "unmapped-field", "d2"),
    ];
    let reordered = vec![
        loss("a", "x", "unmapped-field", "ignored"),
        loss("b", "y", "unmapped-value", ""),
    ];
    compare_losses(&expected, &reordered).expect("order and detail must not matter");
    let missing = vec![loss("a", "x", "unmapped-field", "")];
    assert!(
        compare_losses(&expected, &missing).is_err(),
        "missing-loss error"
    );
    let mut extra = reordered.clone();
    extra.push(loss("c", "z", "degraded", ""));
    assert!(
        compare_losses(&expected, &extra).is_err(),
        "unexpected-loss error"
    );
    compare_losses(&[], &[]).expect("empty loss lists must compare equal");
}

#[test]
fn duplicate_losses_compare_as_multiset() {
    let expected = vec![loss("p", "f", "unmapped-field", "")];
    let doubled = vec![
        loss("p", "f", "unmapped-field", ""),
        loss("p", "f", "unmapped-field", ""),
    ];
    assert!(
        compare_losses(&expected, &doubled).is_err(),
        "reporting the same loss twice must not satisfy a single expectation"
    );
}
