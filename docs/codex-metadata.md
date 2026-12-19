# 检查 Codex 客户端扩展元数据

**适用场景**：调用方想知道请求中出现了哪些 Codex 字段，以及字段的类型和位置，但不想把客户端环境、会话标识或工具清单带到另一个服务。此检查器自 `v4.1.0` 起提供，公开字段清单与按键分类入口自 `v4.1.1` 起提供。

将**原始请求**传给 `inspect_request`，同时把同一份原文交给现有 `DecodeRequestJSON` 等转换入口。不要先构造 typed 请求或转成 IR：那时未知字段可能已经丢失。若调用方已取得 `x-codex-turn-metadata` 兼容头值，用 `inspect_turn` 直接检查其中的 JSON 对象文本，不传头名，也不额外加一层引号。

## 一个请求，两个独立结果

```json
{
  "model": "example-model",
  "input": "hello",
  "metadata": {"public": "yes"},
  "client_metadata": {
    "x-codex-turn-metadata": "{\"request_kind\":\"turn\",\"ui_locale\":\"zh-CN\",\"new.key\":true}"
  }
}
```

普通转换保留 `metadata`，丢弃整个 `client_metadata` 并产生一条 `unmapped-field`。检查器的默认报告如下，它不会改变这条 Loss：

```json
{
  "source": "request",
  "status": "parsed",
  "fields": [
    {"path":["client_metadata","x-codex-turn-metadata"],"classification":"declared","type":"string"},
    {"path":["client_metadata","x-codex-turn-metadata","request_kind"],"classification":"declared","type":"string"},
    {"path":["client_metadata","x-codex-turn-metadata","ui_locale"],"classification":"observed","type":"string"},
    {"path":["client_metadata","x-codex-turn-metadata","new.key"],"classification":"unknown","type":"boolean"}
  ]
}
```

同名字段在不同层可能有不同含义。例如 `parent_response_id` 在外层是已声明键，在内层仍是未知键。`new.key` 只是一个键名。按路径数组比较，不能把路径拼成点分字符串。

## 调用示例

以下 `raw` 为上面的原始请求，`header` 为解出的 turn 对象文本。示例只对头值显式提取界面语言。`ui_locale` 是未经校验的观测值，不推断语言标准、不修改提示词。仅在需要时启用提取，不要把报告或提取值写入日志。

### Go

```go
import "github.com/elkpi/oxa-protocol/go/v4/openai/codex"

// raw 和 header 均为 []byte。
bodyReport := codex.InspectRequest(raw, codex.Options{})
turnReport := codex.InspectTurn(header, codex.Options{IncludeUILocale: true})
```

### TypeScript

```ts
import { inspectRequest, inspectTurn } from "@elkpi/oxa/openai/codex";

const bodyReport = inspectRequest(raw);
const turnReport = inspectTurn(header, { include_ui_locale: true });
```

### Rust

```rust
use oxa_responses::codex::{Options, inspect_request, inspect_turn};

let body_report = inspect_request(raw, &Options::default());
let turn_report = inspect_turn(header, &Options { include_ui_locale: true, ..Default::default() });
```

Rust 使用 `&str`，TypeScript 使用 `string`；从字节读取时由调用方严格解码 UTF-8，避免用替换字符掩盖无效数据。

### Python

```python
from oxa.openai.codex import Options, inspect_request, inspect_turn

body_report = inspect_request(raw)  # str 或 bytes
turn_report = inspect_turn(header, Options(include_ui_locale=True))
```

### C++20

```cpp
#include <oxa/openai/codex.hpp>

namespace codex = oxa::openai::codex;
auto body_report = codex::inspect_request(raw);
auto turn_report = codex::inspect_turn(header, {.include_ui_locale = true});
```

## 如何消费结果

- `absent`：没有 `client_metadata`。空对象、只有扁平键时是 `parsed`，无需伪造 turn 字段。报告结构见 [codex-report.schema.json](../spec/schema/codex-report.schema.json)。
- `parsed`：只说明已成功检查。`declared` 表示在固定源码中有依据；`observed` 表示在客户端样例出现；两者都不提供身份认证或执行授权。`unknown` 不会自动导致错误。
- `malformed` / `limit_exceeded`：只返回稳定的 `code` 和空字段列表，不返回部分结果。网关自行决定如何处置。建议仅按 `source`、`status`、`code` 和分类计数，键名也可能携带敏感内容。
- 默认预算是请求 32 MiB、turn 文本 1 MiB，每份文档深度 128、总对象键数 1,048,576，足以容纳带图片的请求和大型工具 schema。可分别传 `max_request_bytes`、`max_turn_bytes`、`max_depth`、`max_keys`、`max_fields` 调整；Go 使用对应的 `MaxRequestBytes`、`MaxTurnBytes`、`MaxDepth`、`MaxKeys`、`MaxFields`。除 `max_fields` 可调高至硬上限 1,048,576 外，其余预算只能收紧。这是检查器本地预算，不是生产端承诺。检查器不执行 BCP 47、128 字节或非空限制。
- 报告里的键名和 `ui_locale` 是与输入不共享存储的拷贝，可以长期缓存；报告不会让请求正文滞留在内存里。内层 `max_turn_bytes` 在解码载体字符串之前判定，超限时不为其分配解码副本。
- body 和 header 独立检查。Codex [会从兼容头中省略工具清单](https://github.com/openai/codex/blob/9776d3c2ab8e0f822058177ea4db70103e76fcd6/codex-rs/core/src/responses_metadata.rs#L464-L493)，不应要求二者字节相同。调用方自行处理信任边界与冲突。能检查 WebSocket 请求的 `client_metadata` 不代表能重放 WebSocket 会话。

## 枚举清单与按键分类

检查报告只覆盖请求里出现的键。要在上游新增键时主动发现漂移，需要拿到完整清单：把它与自己的准入表逐项比对，任何成员、分类或类型的变化都让测试变红，而不是等生产请求来触发。也不必再为某个键构造载荷去探测类型，直接按键分类即可。

清单是本次发布内置的快照，只描述键和类型，不做准入判断。同一个键在外层和内层分别分类：`parent_response_id` 在外层是已声明键，在内层是未知键；载体键 `x-codex-turn-metadata` 也是如此。键名区分大小写，按原样精确匹配。`kind` 是清单声明的类型，`any` 表示不约束类型，它与报告里的实际 `type` 不是一回事。返回值是值拷贝或只读视图，可以长期持有，不影响检查器与后续调用。

### Go

```go
import "github.com/elkpi/oxa-protocol/go/v4/openai/codex"

catalog := codex.Catalog() // 三个集合按键名升序
for _, key := range catalog.DeclaredFlat { /* 外层已声明键 */ }
for _, field := range catalog.DeclaredTurn { /* field.Key、field.Kind */ }
for _, key := range catalog.ObservedTurn { /* 内层观测键 */ }

classification, kind, listed := codex.ClassifyTurnKey("workspaces") // "declared", "object", true
classification, kind, listed = codex.ClassifyTurnKey("ui_locale") // "observed", "", true
classification, kind, listed = codex.ClassifyTurnKey("new.key") // "unknown", "", false
classification, listed = codex.ClassifyFlatKey(codex.Carrier) // "declared", true
_, _, _ = classification, kind, listed
```

### TypeScript

```ts
import {
  CARRIER,
  catalog,
  classifyFlatKey,
  classifyTurnKey,
} from "@elkpi/oxa/openai/codex";

const { declaredFlat, declaredTurn, observedTurn } = catalog(); // 三个集合按键名升序
classifyTurnKey("workspaces"); // { classification: "declared", kind: "object", listed: true }
classifyTurnKey("ui_locale"); // { classification: "observed", kind: undefined, listed: true }
classifyTurnKey("new.key"); // { classification: "unknown", kind: undefined, listed: false }
classifyFlatKey(CARRIER); // { classification: "declared", listed: true }
```

### Rust

```rust
use oxa_responses::codex::{CARRIER, catalog, classify_flat_key, classify_turn_key};

let fields = catalog(); // 三个集合按键名升序
let turn = classify_turn_key("workspaces");
// turn.classification == "declared", turn.kind == Some("object"), turn.listed == true
let flat = classify_flat_key(CARRIER);
// flat.classification == "declared", flat.listed == true
```

### Python

```python
from oxa.openai.codex import CARRIER, catalog, classify_flat_key, classify_turn_key

fields = catalog()  # 三个集合按键名升序
classify_turn_key("workspaces")  # TurnClassification("declared", "object", True)
classify_turn_key("ui_locale")   # TurnClassification("observed", None, True)
classify_turn_key("new.key")     # TurnClassification("unknown", None, False)
classify_flat_key(CARRIER)       # FlatClassification("declared", True)
```

### C++20

```cpp
#include <oxa/openai/codex.hpp>

namespace codex = oxa::openai::codex;
auto fields = codex::catalog();  // 三个集合按键名升序
auto turn = codex::classify_turn_key("workspaces");
// turn.classification == "declared", turn.kind == std::optional<std::string_view>("object"), turn.listed
auto flat = codex::classify_flat_key(codex::CARRIER);
// flat.classification == "declared", flat.listed
```

`listed` 为 `true` 表示键在清单内（已声明或观测）。清单成员、分类或类型的变化属于发布可见的变更，[变更记录](../CHANGELOG.md)会逐项列出。

## 维护字段清单

[profile 1](codex-metadata-fields.json) 固定在 `rust-v0.178.0-alpha.5` 的源码提交上。各组 `path` 是父路径，类型数组列出直接子键；`any` 只检查存在性。`ui_locale` 来自 Desktop 样例，不是固定声明。参考 [App Server 元数据注入规则](https://github.com/openai/codex/blob/9776d3c2ab8e0f822058177ea4db70103e76fcd6/codex-rs/app-server-protocol/src/protocol/v2/turn.rs#L213-L229) 和 [上游同名键用例](https://github.com/openai/codex/blob/9776d3c2ab8e0f822058177ea4db70103e76fcd6/codex-rs/app-server/tests/suite/v2/client_metadata.rs#L170-L245)。

更新时先固定新的生产端提交，分别比对扁平映射、turn 结构体及 WebSocket 附加键；逐项记录新增、删除、类型、证据或位置变化。这份清单是键名的唯一定义来源：五门语言的检查器不手写键名，公开的只读清单也一样，都只读取生成的字段表。

1. 更新 [spec/23](../spec/23-codex-metadata.md)、清单与[共享检查语料](../testdata/codex-metadata.json)。
2. 运行 `python3 scripts/generate-codex-fields.py`，重新生成 Go、TypeScript、Rust、Python、C++ 的字段表，以及 C++ 公开载体头 `cpp/include/oxa/openai/codex_carrier.hpp`（均带 `DO NOT EDIT` 头注释，不要手改）。
3. `make check-codex-fields`（已并入 `make lint` 与 CI）只比对不写入：清单改动后忘记重新生成、有人手改生成文件，或清单在同一层出现重复键，都会失败。
4. 在[变更记录](../CHANGELOG.md)中逐项列出公开清单新增、删除、重新分类或改类型的键。锁定清单的下游测试会因这些变化变红，发布说明是他们收到的唯一预警。

`make test-python` 还会比对清单与语料，五语言测试分别核对完整报告。只有普通转换行为也需要改变时才修改 `vectors/`。不要直接用这份清单替换网关策略。
