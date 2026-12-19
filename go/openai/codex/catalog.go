package codex

// Carrier 是内层 turn 元数据的载体键，值为 "x-codex-turn-metadata"（spec/23）。
const Carrier = generatedCarrier

// TurnField 是清单中一个内层已声明键及其声明类型。
type TurnField struct {
	Key  string // 清单键名，区分大小写，按 JSON 解转义后的字符串比较
	Kind string // 声明类型："string"、"number"、"boolean"、"object"、"array"、"null"，或 "any"（不约束类型）
}

// FieldCatalog 是本次发布内置的字段清单（spec/23）。它只描述键集合与类型，
// 不做准入判断；三个集合各自按键名升序且无重复。
type FieldCatalog struct {
	DeclaredFlat []string    // 外层 client_metadata 的已声明键
	DeclaredTurn []TurnField // 内层 turn 的已声明键
	ObservedTurn []string    // 内层 turn 的观测键；观测类型不受强制，因此不附类型
}

// Catalog 返回字段清单的值拷贝。改写返回值不影响检查器、分类入口和后续调用。
func Catalog() FieldCatalog {
	turn := make([]TurnField, len(generatedTurn))
	for i, field := range generatedTurn {
		turn[i] = TurnField{Key: field.Key, Kind: field.Kind}
	}
	return FieldCatalog{
		DeclaredFlat: copyKeys(generatedFlat),
		DeclaredTurn: turn,
		ObservedTurn: copyKeys(generatedObservedTurn),
	}
}

// copyKeys 复制键集合；空表返回空切片，调用方不必区分 nil。
func copyKeys(keys []string) []string {
	out := make([]string, len(keys))
	copy(out, keys)
	return out
}

// ClassifyTurnKey 按清单对内层 turn 键分类，不读取载荷，也不做类型匹配：
// 声明类型不是 "any" 时，检查器要求报告的 type 与之一致，否则返回 type_mismatch。
// listed 为 true 表示键在清单内（已声明或观测）；kind 仅对已声明键非空，"any" 表示
// 清单不约束类型。同一个键在外层和内层分别分类，外层用 ClassifyFlatKey。
func ClassifyTurnKey(key string) (classification, kind string, listed bool) {
	if declared, ok := generatedTurnMap[key]; ok {
		return "declared", declared, true
	}
	if generatedObservedSet[key] {
		return "observed", "", true
	}
	return "unknown", "", false
}

// ClassifyFlatKey 按清单对外层 client_metadata 键分类。listed 为 true 表示键已声明；
// 外层没有观测分类，其余键都是 unknown。
func ClassifyFlatKey(key string) (classification string, listed bool) {
	if generatedFlatSet[key] {
		return "declared", true
	}
	return "unknown", false
}
