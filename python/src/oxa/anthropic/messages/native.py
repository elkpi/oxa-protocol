"""Anthropic Messages native options extraction and restoration (spec/15)."""

from __future__ import annotations

import dataclasses
import json
from typing import Any

from oxa.ir import (
    LOSS_DEGRADED,
    LOSS_UNMAPPED_FIELD,
    LOSS_UNMAPPED_VALUE,
    LOSS_UNSUPPORTED_SEMANTIC,
    Loss,
    ReasoningEffort,
    Request,
)
from oxa.ir.native import (
    NATIVE_KIND_CACHE_CONTROL,
    NATIVE_KIND_CONTEXT_MANAGEMENT,
    NATIVE_KIND_DEFER_LOADING,
    NATIVE_KIND_EAGER_INPUT_STREAMING,
    NATIVE_KIND_OUTPUT_EFFORT,
    NATIVE_KIND_THINKING_BUDGET,
    NATIVE_KIND_THINKING_DISPLAY,
    NATIVE_KIND_THINKING_MODE,
    NATIVE_KIND_TOP_K,
    NATIVE_KIND_DISABLE_PARALLEL_TOOL_USE,
    NATIVE_KIND_RESUMPTION,
    NATIVE_SOURCE_ANTHROPIC,
    CACHE_CONTROL_LOSS_DETAIL,
    DEFER_LOADING_LOSS_DETAIL,
    STREAM_OPTIONS_LOSS_DETAIL,
    PROMPT_CACHE_KEY_LOSS_DETAIL,
    PROMPT_CACHE_OPTIONS_LOSS_DETAIL,
    RESUMPTION_DECODE_LOSS_DETAIL,
    RESUMPTION_LOSS_DETAIL,
    NativeAnnotation,
    NativeOmission,
    NativeProjection,
)

def parse_cache_control(cc: Any, path: str) -> tuple[str | None, Loss | None]:
    if not isinstance(cc, dict):
        return None, None
    kind = cc.get("type")
    if kind != "ephemeral":
        return (
            None,
            Loss(
                path=f"{path}.type",
                field="type",
                reason=LOSS_UNMAPPED_VALUE,
                detail=f'unknown cache_control.type "{kind}"',
            ),
        )

    ttl = cc.get("ttl")
    if ttl is not None:
        if ttl not in ("5m", "1h"):
            return (
                None,
                Loss(
                    path=f"{path}.ttl",
                    field="ttl",
                    reason=LOSS_UNMAPPED_VALUE,
                    detail=f'unknown cache_control.ttl "{ttl}"',
                ),
            )
        return json.dumps({"ttl": ttl, "type": "ephemeral"}, separators=(",", ":"), sort_keys=True), None

    return json.dumps({"type": "ephemeral"}, separators=(",", ":"), sort_keys=True), None


def parse_context_management(cm: Any, path: str) -> tuple[str | None, list[Loss]]:
    if not isinstance(cm, dict):
        return None, []
    edits = cm.get("edits")
    if not isinstance(edits, list) or not edits:
        return None, []

    losses: list[Loss] = []
    valid_edits: list[dict[str, Any]] = []

    for i, edit in enumerate(edits):
        if not isinstance(edit, dict):
            continue
        p = f"{path}.edits[{i}]"
        kind = edit.get("type")

        if kind == "clear_tool_uses_20250919":
            for k in edit:
                if k not in (
                    "type",
                    "trigger",
                    "keep",
                    "clear_at_least",
                    "exclude_tools",
                    "clear_tool_inputs",
                ):
                    losses.append(Loss(f"{p}.{k}", k, LOSS_UNMAPPED_FIELD))
            valid = True
            canon_edit: dict[str, Any] = {"type": "clear_tool_uses_20250919"}
            if "trigger" in edit:
                trig = edit["trigger"]
                if isinstance(trig, dict):
                    for k in trig:
                        if k not in ("type", "value"):
                            losses.append(Loss(f"{p}.trigger.{k}", k, LOSS_UNMAPPED_FIELD))
                    if trig.get("type") != "input_tokens":
                        losses.append(Loss(f"{p}.trigger", "trigger", LOSS_UNMAPPED_VALUE))
                        valid = False
                    else:
                        canon_edit["trigger"] = {"type": "input_tokens", "value": trig.get("value")}
                else:
                    losses.append(Loss(f"{p}.trigger", "trigger", LOSS_UNMAPPED_VALUE))
                    valid = False
            if "keep" in edit:
                kp = edit["keep"]
                if isinstance(kp, dict):
                    for k in kp:
                        if k not in ("type", "value"):
                            losses.append(Loss(f"{p}.keep.{k}", k, LOSS_UNMAPPED_FIELD))
                    if kp.get("type") != "tool_uses":
                        losses.append(Loss(f"{p}.keep", "keep", LOSS_UNMAPPED_VALUE))
                        valid = False
                    else:
                        canon_edit["keep"] = {"type": "tool_uses", "value": kp.get("value")}
                else:
                    losses.append(Loss(f"{p}.keep", "keep", LOSS_UNMAPPED_VALUE))
                    valid = False
            if "clear_at_least" in edit:
                cal = edit["clear_at_least"]
                if isinstance(cal, dict):
                    for k in cal:
                        if k not in ("type", "value"):
                            losses.append(Loss(f"{p}.clear_at_least.{k}", k, LOSS_UNMAPPED_FIELD))
                    if cal.get("type") != "input_tokens":
                        losses.append(Loss(f"{p}.clear_at_least", "clear_at_least", LOSS_UNMAPPED_VALUE))
                        valid = False
                    else:
                        canon_edit["clear_at_least"] = {"type": "input_tokens", "value": cal.get("value")}
                else:
                    losses.append(Loss(f"{p}.clear_at_least", "clear_at_least", LOSS_UNMAPPED_VALUE))
                    valid = False
            if "exclude_tools" in edit:
                canon_edit["exclude_tools"] = edit["exclude_tools"]
            if "clear_tool_inputs" in edit:
                canon_edit["clear_tool_inputs"] = edit["clear_tool_inputs"]
            if valid:
                valid_edits.append(canon_edit)

        elif kind == "clear_thinking_20251015":
            for k in edit:
                if k not in ("type", "keep"):
                    losses.append(Loss(f"{p}.{k}", k, LOSS_UNMAPPED_FIELD))
            valid = True
            canon_edit = {"type": "clear_thinking_20251015"}
            if "keep" in edit:
                keep = edit["keep"]
                if isinstance(keep, str):
                    if keep != "all":
                        losses.append(Loss(f"{p}.keep", "keep", LOSS_UNMAPPED_VALUE))
                        valid = False
                    else:
                        canon_edit["keep"] = "all"
                elif isinstance(keep, dict):
                    for k in keep:
                        if k not in ("type", "value"):
                            losses.append(Loss(f"{p}.keep.{k}", k, LOSS_UNMAPPED_FIELD))
                    if keep.get("type") != "thinking_turns":
                        losses.append(Loss(f"{p}.keep", "keep", LOSS_UNMAPPED_VALUE))
                        valid = False
                    else:
                        canon_edit["keep"] = {"type": "thinking_turns", "value": keep.get("value")}
                else:
                    losses.append(Loss(f"{p}.keep", "keep", LOSS_UNMAPPED_VALUE))
                    valid = False
            if valid:
                valid_edits.append(canon_edit)

        elif kind == "compact_20260112":
            for k in edit:
                if k not in ("type", "trigger", "pause_after_compaction"):
                    losses.append(Loss(f"{p}.{k}", k, LOSS_UNMAPPED_FIELD))
            valid = True
            canon_edit = {"type": "compact_20260112"}
            if "trigger" in edit:
                trig = edit["trigger"]
                if isinstance(trig, dict):
                    for k in trig:
                        if k not in ("type", "value"):
                            losses.append(Loss(f"{p}.trigger.{k}", k, LOSS_UNMAPPED_FIELD))
                    if trig.get("type") != "input_tokens":
                        losses.append(Loss(f"{p}.trigger", "trigger", LOSS_UNMAPPED_VALUE))
                        valid = False
                    else:
                        canon_edit["trigger"] = {"type": "input_tokens", "value": trig.get("value")}
                else:
                    losses.append(Loss(f"{p}.trigger", "trigger", LOSS_UNMAPPED_VALUE))
                    valid = False
            if "pause_after_compaction" in edit:
                pause = edit["pause_after_compaction"]
                if not isinstance(pause, bool):
                    losses.append(Loss(f"{p}.pause_after_compaction", "pause_after_compaction", LOSS_UNMAPPED_VALUE))
                    valid = False
                else:
                    canon_edit["pause_after_compaction"] = pause
            if valid:
                valid_edits.append(canon_edit)

        else:
            losses.append(
                Loss(
                    path=p,
                    field="type",
                    reason=LOSS_UNSUPPORTED_SEMANTIC,
                    detail=f'unsupported context edit type "{kind}"',
                )
            )

    if not valid_edits:
        return None, losses

    return json.dumps({"edits": valid_edits}, separators=(",", ":"), sort_keys=True), losses


def decode_request_native(wire: dict[str, Any], req: Request) -> tuple[Request, list[Loss]]:
    losses: list[Loss] = []
    req_native: list[NativeAnnotation] = list(req.native)

    # 1. Thinking
    thinking = wire.get("thinking")
    if isinstance(thinking, dict):
        kind = thinking.get("type")
        if kind == "between_tools":
            if "budget_tokens" in thinking or "display" in thinking:
                raise ValueError("anthropic: cannot specify budget_tokens or display with thinking.type between_tools")
            req_native.append(
                NativeAnnotation(
                    source=NATIVE_SOURCE_ANTHROPIC,
                    kind=NATIVE_KIND_THINKING_MODE,
                    value='"between_tools"',
                    omission=NativeOmission(field="type", reason=LOSS_UNMAPPED_FIELD),
                )
            )
        elif kind in ("adaptive", "disabled"):
            req_native.append(
                NativeAnnotation(
                    source=NATIVE_SOURCE_ANTHROPIC,
                    kind=NATIVE_KIND_THINKING_MODE,
                    value=json.dumps(kind),
                    omission=NativeOmission(field="type", reason=LOSS_UNMAPPED_FIELD),
                )
            )
        elif kind == "enabled":
            has_explicit_effort = (
                isinstance(wire.get("output_config"), dict)
                and wire["output_config"].get("effort") is not None
            )
            omission = (
                NativeOmission(field="type", reason=LOSS_UNMAPPED_FIELD)
                if has_explicit_effort
                else None
            )
            req_native.append(
                NativeAnnotation(
                    source=NATIVE_SOURCE_ANTHROPIC,
                    kind=NATIVE_KIND_THINKING_MODE,
                    value=json.dumps("enabled"),
                    omission=omission,
                )
            )
            budget = thinking.get("budget_tokens")
            if not isinstance(budget, int) or isinstance(budget, bool) or budget <= 0:
                raise ValueError("anthropic: thinking.budget_tokens must be a positive integer")
            if has_explicit_effort:
                req_native.append(
                    NativeAnnotation(
                        source=NATIVE_SOURCE_ANTHROPIC,
                        kind=NATIVE_KIND_THINKING_BUDGET,
                        value=str(budget),
                        omission=NativeOmission(field="budget_tokens", reason=LOSS_UNMAPPED_FIELD),
                    )
                )
            else:
                    derived: ReasoningEffort = (
                        "minimal" if budget <= 1024 else ("low" if budget <= 2048 else ("medium" if budget <= 8192 else "high"))
                    )
                    if req.params is not None:
                        req = dataclasses.replace(
                            req, params=dataclasses.replace(req.params, reasoning_effort=derived)
                        )
                    req_native.append(
                        NativeAnnotation(
                            source=NATIVE_SOURCE_ANTHROPIC,
                            kind=NATIVE_KIND_THINKING_BUDGET,
                            value=str(budget),
                            omission=NativeOmission(
                                field="budget_tokens",
                                reason=LOSS_DEGRADED,
                                detail="budget approximated",
                            ),
                            projection=NativeProjection(origin="budget", effort=derived),
                        )
                    )
        else:
            losses.append(
                Loss(
                    path="thinking.type",
                    field="type",
                    reason=LOSS_UNMAPPED_VALUE,
                    detail=f'unknown thinking.type "{kind}"',
                )
            )

        display = thinking.get("display")
        if display is not None:
            if display in ("summarized", "omitted", "updates"):
                req_native.append(
                    NativeAnnotation(
                        source=NATIVE_SOURCE_ANTHROPIC,
                        kind=NATIVE_KIND_THINKING_DISPLAY,
                        value=json.dumps(display),
                        omission=NativeOmission(field="display", reason=LOSS_UNMAPPED_FIELD),
                    )
                )
            else:
                losses.append(
                    Loss(
                        path="thinking.display",
                        field="display",
                        reason=LOSS_UNMAPPED_VALUE,
                        detail=f'unknown thinking.display "{display}"',
                    )
                )

    # 2. OutputConfig
    output_config = wire.get("output_config")
    if isinstance(output_config, dict):
        effort = output_config.get("effort")
        if effort is not None:
            if effort in ("low", "medium", "high", "xhigh", "max"):
                if req.params is not None:
                    req = dataclasses.replace(
                        req, params=dataclasses.replace(req.params, reasoning_effort=effort)
                    )
                req_native.append(
                    NativeAnnotation(
                        source=NATIVE_SOURCE_ANTHROPIC,
                        kind=NATIVE_KIND_OUTPUT_EFFORT,
                        value=json.dumps(effort),
                        projection=NativeProjection(origin="explicit", effort=effort),
                    )
                )
            else:
                losses.append(
                    Loss(
                        path="output_config.effort",
                        field="effort",
                        reason=LOSS_UNMAPPED_VALUE,
                        detail=f'unknown output_config.effort "{effort}"',
                    )
                )

    # 3. Top-level cache_control
    if "cache_control" in wire:
        canon, l = parse_cache_control(wire["cache_control"], "cache_control")
        if l is not None:
            losses.append(l)
        if canon is not None:
            req_native.append(
                NativeAnnotation(
                    source=NATIVE_SOURCE_ANTHROPIC,
                    kind=NATIVE_KIND_CACHE_CONTROL,
                    value=canon,
                    omission=NativeOmission(field="cache_control", reason=LOSS_UNMAPPED_FIELD, detail=CACHE_CONTROL_LOSS_DETAIL),
                )
            )

    # 4. ContextManagement
    if "context_management" in wire:
        canon, cm_losses = parse_context_management(wire["context_management"], "context_management")
        losses.extend(cm_losses)
        if canon is not None:
            req_native.append(
                NativeAnnotation(
                    source=NATIVE_SOURCE_ANTHROPIC,
                    kind=NATIVE_KIND_CONTEXT_MANAGEMENT,
                    value=canon,
                    omission=NativeOmission(
                        field="context_management", reason=LOSS_UNSUPPORTED_SEMANTIC
                    ),
                )
            )

    # 5. TopK
    if "top_k" in wire and wire["top_k"] is not None:
        k_val = wire["top_k"]
        if not (isinstance(k_val, int) and not isinstance(k_val, bool) and 0 <= k_val <= 9007199254740991):
            raise ValueError("anthropic: top_k must be a non-negative safe integer")
        req_native.append(
            NativeAnnotation(
                source=NATIVE_SOURCE_ANTHROPIC,
                kind=NATIVE_KIND_TOP_K,
                value=str(k_val),
                omission=NativeOmission(field="top_k", reason=LOSS_UNMAPPED_FIELD),
            )
        )

    # 6. DisableParallelToolUse
    tc = wire.get("tool_choice")
    if isinstance(tc, dict) and "disable_parallel_tool_use" in tc:
        flag = tc["disable_parallel_tool_use"]
        if not isinstance(flag, bool):
            raise ValueError("anthropic: tool_choice.disable_parallel_tool_use must be a boolean")
        if tc.get("type") == "none":
            raise ValueError("anthropic: cannot specify disable_parallel_tool_use with tool_choice type none")
        req_native.append(
            NativeAnnotation(
                source=NATIVE_SOURCE_ANTHROPIC,
                kind=NATIVE_KIND_DISABLE_PARALLEL_TOOL_USE,
                value="true" if flag else "false",
                omission=NativeOmission(field="disable_parallel_tool_use", reason=LOSS_UNMAPPED_FIELD),
            )
        )

    # 7. Resumption
    if "resumption" in wire and wire["resumption"] is not None:
        raw_resumption = wire["resumption"]
        if not isinstance(raw_resumption, dict):
            raise ValueError("anthropic: resumption must be an object or null")
        kind = raw_resumption.get("type")
        if kind not in ("enabled", "disabled"):
            raise ValueError("anthropic: resumption.type must be enabled or disabled")
        has_token = "token" in raw_resumption
        if kind == "disabled" and has_token:
            raise ValueError("anthropic: resumption token is not allowed with disabled")
        token: str | None = None
        if has_token and raw_resumption["token"] is not None:
            if not isinstance(raw_resumption["token"], str):
                raise ValueError("anthropic: resumption.token must be a string or null")
            token = raw_resumption["token"]
        canonical = {"type": kind}
        if token is not None:
            canonical["token"] = token
        req_native.append(
            NativeAnnotation(
                source=NATIVE_SOURCE_ANTHROPIC,
                kind=NATIVE_KIND_RESUMPTION,
                value=json.dumps(canonical, separators=(",", ":"), sort_keys=True),
                omission=NativeOmission(
                    field="resumption",
                    reason=LOSS_UNSUPPORTED_SEMANTIC,
                    detail=RESUMPTION_LOSS_DETAIL,
                ),
            )
        )
        losses.append(
            Loss(
                path="resumption",
                field="resumption",
                reason=LOSS_UNSUPPORTED_SEMANTIC,
                detail=RESUMPTION_DECODE_LOSS_DETAIL,
            )
        )

    req = dataclasses.replace(req, native=tuple(req_native))
    return req, losses


def get_block_cache_control(native: tuple[NativeAnnotation, ...]) -> dict[str, Any] | None:
    for n in native or ():
        if n.source == NATIVE_SOURCE_ANTHROPIC and n.kind == NATIVE_KIND_CACHE_CONTROL:
            try:
                return json.loads(n.value)
            except Exception:
                return None
    for n in native or ():
        if n.source == "openai" and n.kind == "prompt_cache_breakpoint":
            return {"type": "ephemeral"}
    return None


def get_tool_defer_loading(native: tuple[NativeAnnotation, ...] | list[NativeAnnotation] | None) -> bool:
    if not native:
        return False
    for n in native:
        if n.source in (NATIVE_SOURCE_ANTHROPIC, "openai") and n.kind == NATIVE_KIND_DEFER_LOADING:
            try:
                return json.loads(n.value) is True
            except Exception:
                return n.value == "true"
    return False


def get_tool_eager_input_streaming(native: tuple[NativeAnnotation, ...] | list[NativeAnnotation] | None) -> bool | None:
    if not native:
        return None
    for n in native:
        if n.kind == NATIVE_KIND_EAGER_INPUT_STREAMING:
            try:
                parsed = json.loads(n.value)
                if isinstance(parsed, bool):
                    return parsed
            except Exception:
                pass
    return None


def encode_request_native(req: Request, wire: dict[str, Any]) -> list[Loss]:
    losses: list[Loss] = []

    native_mode: str | None = None
    native_budget: int | None = None
    native_budget_proj: NativeProjection | None = None
    native_display: str | None = None
    native_effort: str | None = None
    native_effort_proj: NativeProjection | None = None

    for i, n in enumerate(req.native):
        if n.source == "openai":
            if n.kind in ("max_completion_tokens", "stream"):
                continue
            if n.kind == "store":
                try:
                    if json.loads(n.value) is True:
                        field = n.omission.field if n.omission and n.omission.field else "store"
                        reason = n.omission.reason if n.omission and n.omission.reason else LOSS_UNSUPPORTED_SEMANTIC
                        detail = n.omission.detail if n.omission and n.omission.detail else "target does not support output retention"
                        losses.append(Loss(path=f"native[{i}]", field=field, reason=reason, detail=detail))
                except Exception:
                    pass
                continue
            if n.kind == "stream_options":
                try:
                    so = json.loads(n.value)
                    if isinstance(so, dict) and so.get("include_usage") is True:
                        field = n.omission.field if n.omission and n.omission.field else "stream_options"
                        reason = n.omission.reason if n.omission and n.omission.reason else LOSS_DEGRADED
                        detail = n.omission.detail if n.omission and n.omission.detail else STREAM_OPTIONS_LOSS_DETAIL
                        losses.append(Loss(path=f"native[{i}]", field=field, reason=reason, detail=detail))
                except Exception:
                    pass
                continue
            if n.kind == "prompt_cache_key":
                field = n.omission.field if n.omission and n.omission.field else "prompt_cache_key"
                reason = n.omission.reason if n.omission and n.omission.reason else LOSS_UNMAPPED_FIELD
                detail = n.omission.detail if n.omission and n.omission.detail else PROMPT_CACHE_KEY_LOSS_DETAIL
                losses.append(Loss(path=f"native[{i}]", field=field, reason=reason, detail=detail))
                continue
            if n.kind == "prompt_cache_options":
                field = n.omission.field if n.omission and n.omission.field else "prompt_cache_options"
                reason = n.omission.reason if n.omission and n.omission.reason else LOSS_UNMAPPED_FIELD
                detail = n.omission.detail if n.omission and n.omission.detail else PROMPT_CACHE_OPTIONS_LOSS_DETAIL
                losses.append(Loss(path=f"native[{i}]", field=field, reason=reason, detail=detail))
                continue
            if n.omission:
                losses.append(Loss(path=f"native[{i}]", field=n.omission.field, reason=n.omission.reason, detail=n.omission.detail or ""))
            else:
                losses.append(Loss(path=f"native[{i}]", field="kind", reason=LOSS_UNSUPPORTED_SEMANTIC, detail=f'unsupported native option kind "{n.kind}"'))
            continue
        elif n.source == "google":
            if n.kind == NATIVE_KIND_TOP_K:
                try:
                    wire["top_k"] = int(json.loads(n.value))
                except Exception:
                    pass
            elif n.kind == "safety_settings":
                losses.append(
                    Loss(
                        path=f"native[{i}]",
                        field="safety_settings",
                        reason=LOSS_UNSUPPORTED_SEMANTIC,
                        detail="Gemini safety settings have no target equivalent",
                    )
                )
            elif n.kind == "thinking_include_thoughts":
                losses.append(
                    Loss(
                        path=f"native[{i}]",
                        field="thinking_include_thoughts",
                        reason=LOSS_UNMAPPED_FIELD,
                        detail="Gemini thinking includeThoughts has no target equivalent",
                    )
                )
            elif n.kind == "thinking_budget":
                projected = n.projection is not None and n.projection.origin == "budget"
                losses.append(
                    Loss(
                        path=f"native[{i}]",
                        field="thinking_budget",
                        reason=LOSS_DEGRADED if projected else LOSS_UNMAPPED_FIELD,
                        detail=(
                            "thinking budget was projected to a reasoning effort"
                            if projected
                            else "thinking budget has no field when a thinking level is set"
                        ),
                    )
                )
            continue
        elif n.source != NATIVE_SOURCE_ANTHROPIC:
            losses.append(
                Loss(
                    path=f"native[{i}]",
                    field="source",
                    reason=LOSS_UNSUPPORTED_SEMANTIC,
                    detail=f'unsupported native option source "{n.source}"',
                )
            )
            continue
        if n.kind == NATIVE_KIND_THINKING_MODE:
            try:
                native_mode = json.loads(n.value)
            except Exception:
                pass
        elif n.kind == NATIVE_KIND_THINKING_BUDGET:
            try:
                native_budget = int(n.value)
                native_budget_proj = n.projection
            except Exception:
                pass
        elif n.kind == NATIVE_KIND_THINKING_DISPLAY:
            try:
                native_display = json.loads(n.value)
            except Exception:
                pass
        elif n.kind == NATIVE_KIND_OUTPUT_EFFORT:
            try:
                native_effort = json.loads(n.value)
                native_effort_proj = n.projection
            except Exception:
                pass
        elif n.kind == NATIVE_KIND_CACHE_CONTROL:
            try:
                wire["cache_control"] = json.loads(n.value)
            except Exception:
                pass
        elif n.kind == NATIVE_KIND_CONTEXT_MANAGEMENT:
            try:
                wire["context_management"] = json.loads(n.value)
            except Exception:
                pass
        elif n.kind == NATIVE_KIND_TOP_K:
            try:
                wire["top_k"] = int(json.loads(n.value))
            except Exception:
                pass
        elif n.kind == NATIVE_KIND_DISABLE_PARALLEL_TOOL_USE:
            try:
                flag = json.loads(n.value) is True
                if (
                    "tool_choice" in wire
                    and isinstance(wire["tool_choice"], dict)
                    and wire["tool_choice"].get("type") != "none"
                ):
                    if req.tool_choice is None or req.tool_choice.disable_parallel is None:
                        wire["tool_choice"]["disable_parallel_tool_use"] = flag
                else:
                    raise ValueError("anthropic: cannot specify disable_parallel_tool_use when tool_choice is none or not specified")
            except Exception as e:
                if "cannot specify disable_parallel_tool_use" in str(e):
                    raise
        elif n.kind == NATIVE_KIND_RESUMPTION:
            try:
                parsed = json.loads(n.value)
            except Exception as exc:
                raise ValueError("anthropic: resumption annotation is invalid") from exc
            if not isinstance(parsed, dict):
                raise ValueError("anthropic: resumption annotation is invalid")
            kind = parsed.get("type")
            if kind not in ("enabled", "disabled"):
                raise ValueError("anthropic: resumption annotation type is invalid")
            if kind == "disabled" and "token" in parsed:
                raise ValueError("anthropic: resumption annotation token is not allowed with disabled")
            token = parsed.get("token")
            if token is not None and not isinstance(token, str):
                raise ValueError("anthropic: resumption annotation token must be a string")
            wire["resumption"] = {"type": kind}
            if isinstance(token, str):
                wire["resumption"]["token"] = token
        else:
            losses.append(
                Loss(
                    path=f"native[{i}]",
                    field="kind",
                    reason=LOSS_UNSUPPORTED_SEMANTIC,
                    detail=f'unsupported native option kind "{n.kind}"',
                )
            )

    current_effort = req.params.reasoning_effort if req.params else None

    if native_mode is not None or native_effort is not None or current_effort is not None:
        if native_mode == "between_tools":
            if native_budget is not None or native_display is not None:
                raise ValueError("anthropic: cannot specify budget_tokens or display with thinking.type between_tools")
            wire["thinking"] = {"type": "between_tools"}
            if current_effort is not None:
                wire["output_config"] = {"effort": current_effort}
        elif native_mode == "disabled":
            wire["thinking"] = {"type": "disabled"}
            if native_effort is not None or native_effort_proj is not None:
                if current_effort is not None:
                    wire["output_config"] = {"effort": current_effort}
        elif native_mode == "adaptive":
            t_wire: dict[str, Any] = {"type": "adaptive"}
            if native_display is not None:
                t_wire["display"] = native_display
            wire["thinking"] = t_wire
            if current_effort is not None:
                wire["output_config"] = {"effort": current_effort}
        elif native_mode == "enabled":
            if native_budget is not None:
                if native_budget_proj is not None and native_budget_proj.origin == "budget":
                    if native_budget_proj.effort == current_effort:
                        t_wire = {"type": "enabled", "budget_tokens": native_budget}
                        if native_display is not None:
                            t_wire["display"] = native_display
                        wire["thinking"] = t_wire
                    elif current_effort is not None:
                        budgets: dict[str, int] = {
                            "minimal": 1024,
                            "low": 2048,
                            "medium": 8192,
                            "high": 16384,
                        }
                        if current_effort in budgets:
                            t_wire = {
                                "type": "enabled",
                                "budget_tokens": budgets[current_effort],
                            }
                            if native_display is not None:
                                t_wire["display"] = native_display
                            wire["thinking"] = t_wire
                            losses.append(
                                Loss(
                                    path="params.reasoning_effort",
                                    field="reasoning_effort",
                                    reason=LOSS_DEGRADED,
                                    detail="budget approximated",
                                )
                            )
                        else:  # xhigh / max
                            t_wire = {"type": "adaptive"}
                            if native_display is not None:
                                t_wire["display"] = native_display
                            wire["thinking"] = t_wire
                            wire["output_config"] = {"effort": current_effort}
                            losses.append(
                                Loss(
                                    path="params.reasoning_effort",
                                    field="reasoning_effort",
                                    reason=LOSS_DEGRADED,
                                    detail="switched to adaptive thinking mode for extended effort",
                                )
                            )
                    else:
                        wire.pop("thinking", None)
                        losses.append(
                            Loss(
                                path="thinking",
                                field="thinking",
                                reason=LOSS_UNSUPPORTED_SEMANTIC,
                                detail="thinking configuration invalidated after clearing reasoning_effort",
                            )
                        )
                else:
                    t_wire = {"type": "enabled", "budget_tokens": native_budget}
                    if native_display is not None:
                        t_wire["display"] = native_display
                    wire["thinking"] = t_wire
                    if current_effort is not None:
                        wire["output_config"] = {"effort": current_effort}
        else:
            if native_effort is not None or native_effort_proj is not None:
                if current_effort is not None:
                    wire["output_config"] = {"effort": current_effort}
            elif current_effort is not None:
                budgets = {
                    "minimal": 1024,
                    "low": 2048,
                    "medium": 8192,
                    "high": 16384,
                }
                if current_effort in budgets:
                    wire["thinking"] = {
                        "type": "enabled",
                        "budget_tokens": budgets[current_effort],
                    }
                    losses.append(
                        Loss(
                            path="params.reasoning_effort",
                            field="reasoning_effort",
                            reason=LOSS_DEGRADED,
                            detail="budget approximated",
                        )
                    )
                else:
                    wire["thinking"] = {"type": "adaptive"}
                    wire["output_config"] = {"effort": current_effort}

    return losses
