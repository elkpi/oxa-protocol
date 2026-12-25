//! Shared-workload performance baseline runner for the Rust crates.
//!
//! Run with: cargo run --release --example bench -p oxa-vectest -- \
//!   --workloads <generated-dir> --sample-ms 100 --samples 5

use std::error::Error;
use std::hint::black_box;
use std::path::PathBuf;
use std::time::Instant;

use oxa_ir::Event;

type BoxError = Box<dyn Error>;

struct Args {
    workloads: PathBuf,
    sample_ms: u64,
    samples: usize,
}

fn fail(message: impl Into<String>) -> BoxError {
    Box::new(std::io::Error::new(
        std::io::ErrorKind::InvalidData,
        message.into(),
    ))
}

fn parse_positive(value: &str, flag: &str) -> Result<u64, BoxError> {
    let parsed = value
        .parse::<u64>()
        .map_err(|_| fail(format!("{flag} must be a positive integer")))?;
    if parsed == 0 {
        return Err(fail(format!("{flag} must be a positive integer")));
    }
    Ok(parsed)
}

fn parse_args() -> Result<Args, BoxError> {
    let mut workloads: Option<PathBuf> = None;
    let mut sample_ms = 100u64;
    let mut samples = 5usize;
    let mut args = std::env::args().skip(1);
    while let Some(arg) = args.next() {
        match arg.as_str() {
            "--workloads" => {
                let value = args
                    .next()
                    .ok_or_else(|| fail("--workloads requires a directory"))?;
                workloads = Some(PathBuf::from(value));
            }
            "--sample-ms" => {
                let value = args
                    .next()
                    .ok_or_else(|| fail("--sample-ms requires a value"))?;
                sample_ms = parse_positive(&value, "--sample-ms")?;
            }
            "--samples" => {
                let value = args
                    .next()
                    .ok_or_else(|| fail("--samples requires a value"))?;
                samples = parse_positive(&value, "--samples")? as usize;
            }
            other => return Err(fail(format!("unknown argument {other}"))),
        }
    }
    let workloads = workloads.ok_or_else(|| fail("--workloads is required"))?;
    Ok(Args {
        workloads,
        sample_ms,
        samples,
    })
}

fn read_text(path: &PathBuf) -> Result<String, BoxError> {
    std::fs::read_to_string(path)
        .map_err(|error| fail(format!("cannot read {}: {error}", path.display())))
}

fn read_lines(path: &PathBuf) -> Result<Vec<String>, BoxError> {
    let text = read_text(path)?;
    Ok(text.lines().map(str::to_owned).collect())
}

fn require(condition: bool, message: &str) -> Result<(), BoxError> {
    if condition {
        Ok(())
    } else {
        Err(fail(message))
    }
}

fn measure<F, T>(mut f: F, sample_ms: u64, samples: usize) -> Vec<f64>
where
    F: FnMut() -> T,
{
    let _ = black_box(f());
    let mut batch: u64 = 1;
    let elapsed_ns: u128 = loop {
        let start = Instant::now();
        for _ in 0..batch {
            let result = f();
            let _ = black_box(result);
        }
        let elapsed = start.elapsed().as_nanos();
        if elapsed >= 20_000_000 || batch >= 1_000_000 {
            break elapsed;
        }
        batch *= 2;
    };
    let ns_per_op = elapsed_ns as f64 / batch as f64;
    let raw_iterations = (sample_ms as f64 * 1_000_000.0) / ns_per_op.max(1.0);
    let iterations = (raw_iterations.round() as u64).clamp(1, 1_000_000);
    let mut measured = Vec::with_capacity(samples);
    for _ in 0..samples {
        let start = Instant::now();
        for _ in 0..iterations {
            let result = f();
            let _ = black_box(result);
        }
        measured.push(start.elapsed().as_nanos() as f64 / iterations as f64);
    }
    measured
}

fn emit<F, T>(workload: &str, operation: &str, f: F, sample_ms: u64, samples: usize)
where
    F: FnMut() -> T,
{
    let measured = measure(f, sample_ms, samples);
    println!(
        "{{\"language\":\"rust\",\"workload\":\"{workload}\",\"operation\":\"{operation}\",\"samples_ns_per_op\":{measured:?}}}"
    );
}

fn decode_chat_stream(lines: &[String], expected: usize) -> Result<Vec<Event>, BoxError> {
    let config = oxa_chatcompletions::Config::default();
    let mut decoder = oxa_chatcompletions::StreamDecoder::new(&config);
    let mut events = Vec::new();
    for line in lines {
        events.extend(decoder.feed_json(line)?);
    }
    events.extend(decoder.flush()?);
    require(decoder.losses().is_empty(), "chat stream decode losses")?;
    require(events.len() == expected, "chat stream event count")?;
    Ok(events)
}

fn encode_chat_stream(events: &[Event]) -> Result<(), BoxError> {
    let config = oxa_chatcompletions::Config::default();
    let mut encoder = oxa_chatcompletions::StreamEncoder::new(&config);
    for event in events {
        let (_, losses) = encoder.apply(event)?;
        require(losses.is_empty(), "chat stream encode losses")?;
    }
    Ok(())
}

fn decode_responses_stream(lines: &[String], expected: usize) -> Result<Vec<Event>, BoxError> {
    let config = oxa_responses::Config::default();
    let mut decoder = oxa_responses::StreamDecoder::new(&config);
    let mut events = Vec::new();
    for line in lines {
        events.extend(decoder.feed_json(line)?);
    }
    events.extend(decoder.flush()?);
    require(
        decoder.losses().is_empty(),
        "responses stream decode losses",
    )?;
    require(events.len() == expected, "responses stream event count")?;
    Ok(events)
}

fn encode_responses_stream(events: &[Event]) -> Result<(), BoxError> {
    let config = oxa_responses::Config::default();
    let mut encoder = oxa_responses::StreamEncoder::new(&config);
    for event in events {
        let (_, losses) = encoder.apply(event)?;
        require(losses.is_empty(), "responses stream encode losses")?;
    }
    Ok(())
}

fn decode_gemini_stream(lines: &[String], expected: usize) -> Result<Vec<Event>, BoxError> {
    let config = oxa_gemini::Config::default();
    let mut decoder = oxa_gemini::StreamDecoder::new(&config);
    let mut events = Vec::new();
    for line in lines {
        events.extend(decoder.feed_json(line)?);
    }
    events.extend(decoder.flush()?);
    require(decoder.losses().is_empty(), "gemini stream decode losses")?;
    require(events.len() == expected, "gemini stream event count")?;
    Ok(events)
}

fn encode_gemini_stream(events: &[Event]) -> Result<(), BoxError> {
    let config = oxa_gemini::Config::default();
    let mut encoder = oxa_gemini::StreamEncoder::new(&config);
    for event in events {
        let (_, losses) = encoder.apply(event)?;
        require(losses.is_empty(), "gemini stream encode losses")?;
    }
    Ok(())
}

fn main() -> Result<(), BoxError> {
    let args = parse_args()?;
    let path = |name: &str| args.workloads.join(name);

    let chat_config = oxa_chatcompletions::Config::default();
    let chat_text_raw = read_text(&path("chat_text.json"))?;
    let (chat_text, losses) =
        oxa_chatcompletions::decode_request_json(&chat_text_raw, &chat_config)?;
    require(losses.is_empty(), "chat_text decode losses")?;
    require(chat_text.messages.len() == 512, "chat_text message count")?;
    let (chat_text_wire, losses) = oxa_chatcompletions::encode_request(&chat_text, &chat_config)?;
    require(losses.is_empty(), "chat_text encode losses")?;
    require(
        chat_text_wire.messages.len() == 512,
        "chat_text encode count",
    )?;
    emit(
        "chat_text",
        "decode_request_json",
        || {
            let (request, _) =
                oxa_chatcompletions::decode_request_json(&chat_text_raw, &chat_config).unwrap();
            request.messages.len()
        },
        args.sample_ms,
        args.samples,
    );
    emit(
        "chat_text",
        "encode_request",
        || {
            let (wire, _) = oxa_chatcompletions::encode_request(&chat_text, &chat_config).unwrap();
            wire.messages.len()
        },
        args.sample_ms,
        args.samples,
    );

    let chat_tools_raw = read_text(&path("chat_tools.json"))?;
    let (chat_tools, losses) =
        oxa_chatcompletions::decode_request_json(&chat_tools_raw, &chat_config)?;
    require(losses.is_empty(), "chat_tools decode losses")?;
    require(
        chat_tools
            .tools
            .as_ref()
            .is_some_and(|tools| tools.len() == 128),
        "chat_tools tool count",
    )?;
    let (chat_tools_wire, losses) = oxa_chatcompletions::encode_request(&chat_tools, &chat_config)?;
    require(losses.is_empty(), "chat_tools encode losses")?;
    require(
        chat_tools_wire
            .tools
            .as_ref()
            .is_some_and(|tools| tools.len() == 128),
        "chat_tools encode count",
    )?;
    emit(
        "chat_tools",
        "decode_request_json",
        || {
            let (request, _) =
                oxa_chatcompletions::decode_request_json(&chat_tools_raw, &chat_config).unwrap();
            request.tools.as_ref().map_or(0, |tools| tools.len())
        },
        args.sample_ms,
        args.samples,
    );
    emit(
        "chat_tools",
        "encode_request",
        || {
            let (wire, _) = oxa_chatcompletions::encode_request(&chat_tools, &chat_config).unwrap();
            wire.tools.as_ref().map_or(0, |tools| tools.len())
        },
        args.sample_ms,
        args.samples,
    );

    let responses_config = oxa_responses::Config::default();
    let responses_raw = read_text(&path("responses_containers.json"))?;
    let (responses, losses) =
        oxa_responses::decode_request_json(&responses_raw, &responses_config)?;
    require(losses.is_empty(), "responses_containers decode losses")?;
    require(
        responses
            .tools
            .as_ref()
            .is_some_and(|tools| tools.len() == 64),
        "responses_containers tool count",
    )?;
    let (responses_wire, losses) = oxa_responses::encode_request(&responses, &responses_config)?;
    require(losses.is_empty(), "responses_containers encode losses")?;
    require(
        responses_wire.tools.len() == 1,
        "responses_containers encode count",
    )?;
    emit(
        "responses_containers",
        "decode_request_json",
        || {
            let (request, _) =
                oxa_responses::decode_request_json(&responses_raw, &responses_config).unwrap();
            request.tools.as_ref().map_or(0, |tools| tools.len())
        },
        args.sample_ms,
        args.samples,
    );
    emit(
        "responses_containers",
        "encode_request",
        || {
            let (wire, _) = oxa_responses::encode_request(&responses, &responses_config).unwrap();
            wire.tools.len()
        },
        args.sample_ms,
        args.samples,
    );

    let anthropic_config = oxa_anthropic::Config::default();
    let anthropic_raw = read_text(&path("anthropic_nested_tool_result.json"))?;
    let (anthropic, losses) =
        oxa_anthropic::decode_request_json(&anthropic_raw, &anthropic_config)?;
    require(losses.is_empty(), "anthropic_nested decode losses")?;
    require(
        anthropic.messages.len() == 12,
        "anthropic_nested message count",
    )?;
    let (anthropic_wire, losses) = oxa_anthropic::encode_request(&anthropic, &anthropic_config)?;
    require(losses.is_empty(), "anthropic_nested encode losses")?;
    require(
        anthropic_wire.messages.len() == 12,
        "anthropic_nested encode count",
    )?;
    emit(
        "anthropic_nested_tool_result",
        "decode_request_json",
        || {
            let (request, _) =
                oxa_anthropic::decode_request_json(&anthropic_raw, &anthropic_config).unwrap();
            request.messages.len()
        },
        args.sample_ms,
        args.samples,
    );
    emit(
        "anthropic_nested_tool_result",
        "encode_request",
        || {
            let (wire, _) = oxa_anthropic::encode_request(&anthropic, &anthropic_config).unwrap();
            wire.messages.len()
        },
        args.sample_ms,
        args.samples,
    );

    let strict_config = oxa_anthropic::Config {
        host_schema_validation: true,
        ..oxa_anthropic::Config::default()
    };
    let schema_raw = read_text(&path("anthropic_schema_no_ref.json"))?;
    let (schema, losses) = oxa_anthropic::decode_request_json(&schema_raw, &strict_config)?;
    require(losses.is_empty(), "anthropic_schema decode losses")?;
    require(
        schema.tools.as_ref().is_some_and(|tools| tools.len() == 1),
        "anthropic_schema tool count",
    )?;
    let (strict_wire, losses) =
        oxa_anthropic::encode_request_strict_schema(&schema, &strict_config, "")?;
    require(losses.is_empty(), "anthropic_schema strict losses")?;
    require(
        strict_wire
            .as_ref()
            .and_then(|wire| wire.tools.as_ref())
            .is_some_and(|tools| tools.len() == 1),
        "anthropic_schema strict encode",
    )?;
    emit(
        "anthropic_schema_no_ref",
        "encode_request_strict_schema",
        || {
            let (wire, _) =
                oxa_anthropic::encode_request_strict_schema(&schema, &strict_config, "").unwrap();
            wire.is_some()
        },
        args.sample_ms,
        args.samples,
    );

    let chat_stream_text_lines = read_lines(&path("chat_stream_text.jsonl"))?;
    let chat_stream_text_events = decode_chat_stream(&chat_stream_text_lines, 2053)?;
    encode_chat_stream(&chat_stream_text_events)?;
    emit(
        "chat_stream_text",
        "stream_decode",
        || {
            decode_chat_stream(&chat_stream_text_lines, 2053)
                .unwrap()
                .len()
        },
        args.sample_ms,
        args.samples,
    );
    emit(
        "chat_stream_text",
        "stream_encode",
        || {
            encode_chat_stream(&chat_stream_text_events).unwrap();
        },
        args.sample_ms,
        args.samples,
    );

    let chat_stream_tools_lines = read_lines(&path("chat_stream_tools.jsonl"))?;
    let chat_stream_tools_events = decode_chat_stream(&chat_stream_tools_lines, 483)?;
    encode_chat_stream(&chat_stream_tools_events)?;
    emit(
        "chat_stream_tools",
        "stream_decode",
        || {
            decode_chat_stream(&chat_stream_tools_lines, 483)
                .unwrap()
                .len()
        },
        args.sample_ms,
        args.samples,
    );
    emit(
        "chat_stream_tools",
        "stream_encode",
        || {
            encode_chat_stream(&chat_stream_tools_events).unwrap();
        },
        args.sample_ms,
        args.samples,
    );

    let responses_stream_lines = read_lines(&path("responses_stream_text.jsonl"))?;
    let responses_stream_events = decode_responses_stream(&responses_stream_lines, 1029)?;
    encode_responses_stream(&responses_stream_events)?;
    emit(
        "responses_stream_text",
        "stream_decode",
        || {
            decode_responses_stream(&responses_stream_lines, 1029)
                .unwrap()
                .len()
        },
        args.sample_ms,
        args.samples,
    );
    emit(
        "responses_stream_text",
        "stream_encode",
        || {
            encode_responses_stream(&responses_stream_events).unwrap();
        },
        args.sample_ms,
        args.samples,
    );

    let gemini_stream_lines = read_lines(&path("gemini_stream_text.jsonl"))?;
    let gemini_stream_events = decode_gemini_stream(&gemini_stream_lines, 1030)?;
    encode_gemini_stream(&gemini_stream_events)?;
    emit(
        "gemini_stream_text",
        "stream_decode",
        || {
            decode_gemini_stream(&gemini_stream_lines, 1030)
                .unwrap()
                .len()
        },
        args.sample_ms,
        args.samples,
    );
    emit(
        "gemini_stream_text",
        "stream_encode",
        || {
            encode_gemini_stream(&gemini_stream_events).unwrap();
        },
        args.sample_ms,
        args.samples,
    );

    Ok(())
}
