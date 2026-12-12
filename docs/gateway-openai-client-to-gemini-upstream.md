# OpenAI Chat Completions client to Gemini upstream

This guide describes composing the Go faces through the oxa IR. The Gemini
face is in progress: the cross-face vector matrix and the other language
implementations are not complete. Test the conversion against your target
Gemini endpoint before relying on it in production.

oxa converts data in process. The application owns authentication, model
selection, the HTTP request, retries, and streaming transport.

## Convert a request

Decode the Chat Completions body, inspect its losses, and encode the resulting
IR as a Gemini `generateContent` body:

```go
package main

import (
    "fmt"

    "github.com/elkpi/oxa-protocol/go/v4/google/gemini"
    "github.com/elkpi/oxa-protocol/go/v4/openai/chatcompletions"
)

func main() {
    input := []byte(`{"model":"gemini-2.5-flash","messages":[{"role":"user","content":"Hello"}]}`)
    request, decodeLosses, err := chatcompletions.DecodeRequestJSON(input)
    if err != nil {
        panic(err)
    }
    body, encodeLosses, err := gemini.EncodeRequestJSON(request)
    if err != nil {
        panic(err)
    }
    fmt.Printf("request model: %s\nGemini body: %s\n", request.Model, body)
    fmt.Printf("decode losses: %v; encode losses: %v\n", decodeLosses, encodeLosses)
}
```

Use the model name chosen by your application in the endpoint path
`/v1beta/models/{model}:generateContent`; the Gemini encoder does not put the
model into the body. Treat loss handling as application policy: the example
prints losses, while a gateway may reject a conversion when a field is dropped.

For a Gemini request decoded from a body without `model`, the caller can pass
`gemini.WithRequestModel(model)` to `gemini.DecodeRequestJSON`. The option
supplies the model from the endpoint path; a body model takes precedence.

## Signatures in tool history

Gemini `thoughtSignature` is an opaque replay token. The Gemini face carries
it on IR text or tool-use blocks. Chat Completions has no corresponding field:
encoding a signed block to Chat Completions reports an `unmapped-field` loss.
If the client sends the history back without a function-call signature, the
Gemini request encoder omits it and reports a `degraded` loss. Gemini may
reject that history.

A gateway that needs a continuing Gemini tool loop must retain and restore the
original signature to the matching IR tool-use block before encoding. Google
also documents `skip_thought_signature_validator` as a last-resort placeholder;
oxa does not insert it. The gateway is responsible for choosing that policy.

## Schema dialects

Gemini's `parameters` / `responseSchema` and standard JSON Schema variants can
use different dialects. The default encoders carry schemas without translating
dialects, so a schema accepted by one provider can be rejected by another even
if conversion reported no loss. The strict-schema entry point
(`EncodeRequestStrictSchema` and its equivalents, spec/23) either rewrites a
schema by a documented equivalence, carries it on the Gemini host that accepts
it, or refuses the request with one loss per unverifiable keyword. It does not
invent a response-format name; pass a fallback name when the OpenAI face
requires one. Validate the result against the destination API separately:
strict encoding checks the schema language, not a model's enforcement.

## Consecutive roles

The Gemini encoder combines adjacent messages with the same role. A user
message containing a tool result remains separate from the following message.
Some Gemini endpoint/model combinations have historically rejected consecutive
same-role contents, so verify that case against the endpoint you use.

## Streaming

For `streamGenerateContent?alt=sse`, frame the byte stream with the `go/sse`
adapter, then feed each frame's JSON `data` to `gemini.StreamDecoder.FeedJSON`.
Apply the resulting ordered IR events to the target face's stream encoder;
collect decoder and encoder losses separately. After the terminal chunk, call
`Flush` on the decoder to confirm completion. oxa does not parse the alternative
JSON-array transport framing.

When writing Gemini stream chunks back out, marshal them with
`gemini.EncodeStreamChunkJSON(chunk)` rather than `json.Marshal`: the helper
restores the exact `functionCall.args` token, which `encoding/json` would
otherwise compact (INV-1). The same rule applies to the non-streaming
`EncodeRequestJSON`/`EncodeResponseJSON` helpers, which already do it.
