package codex_test

import (
	"encoding/json"
	"os"
	"reflect"
	"sort"
	"sync"
	"testing"

	"github.com/elkpi/oxa-protocol/go/v4/openai/codex"
)

// catalogProbes 是能通过已声明类型检查的最小载荷值。
var catalogProbes = map[string]string{
	"string": `"probe"`, "number": `1`, "boolean": `true`, "object": `{}`,
	"array": `[]`, "null": `null`, "any": `"probe"`,
}

// expectedCatalog 直接从 docs/codex-metadata-fields.json 推导期望值，不经过生成表，
// 三个集合按键名升序返回。
func expectedCatalog(t *testing.T) codex.FieldCatalog {
	t.Helper()
	raw, err := os.ReadFile("../../../docs/codex-metadata-fields.json")
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Groups []map[string]json.RawMessage `json:"groups"`
	}
	if err = json.Unmarshal(raw, &manifest); err != nil || len(manifest.Groups) == 0 {
		t.Fatalf("read field catalog: %v", err)
	}
	decode := func(data json.RawMessage, v any) {
		t.Helper()
		if err := json.Unmarshal(data, v); err != nil {
			t.Fatal(err)
		}
	}
	want := codex.FieldCatalog{
		DeclaredFlat: []string{}, DeclaredTurn: []codex.TurnField{}, ObservedTurn: []string{},
	}
	for _, group := range manifest.Groups {
		var path []string
		var classification string
		decode(group["path"], &path)
		decode(group["classification"], &classification)
		for kind, bucket := range group {
			if kind == "path" || kind == "classification" || kind == "source" {
				continue
			}
			var names []string
			decode(bucket, &names)
			switch {
			case classification == "observed":
				want.ObservedTurn = append(want.ObservedTurn, names...)
			case len(path) == 1:
				want.DeclaredFlat = append(want.DeclaredFlat, names...)
			default:
				for _, name := range names {
					want.DeclaredTurn = append(want.DeclaredTurn, codex.TurnField{Key: name, Kind: kind})
				}
			}
		}
	}
	// 清单按来源分组，map 的遍历顺序也不固定：契约要求升序，排序后再比较。
	sort.Strings(want.DeclaredFlat)
	sort.Slice(want.DeclaredTurn, func(i, j int) bool {
		return want.DeclaredTurn[i].Key < want.DeclaredTurn[j].Key
	})
	sort.Strings(want.ObservedTurn)
	return want
}

// 公开清单必须等于清单文件的推导结果，期望值不经过生成表。
func TestCatalogMatchesManifest(t *testing.T) {
	if got, want := codex.Catalog(), expectedCatalog(t); !reflect.DeepEqual(got, want) {
		t.Fatalf("Catalog() 与字段清单不一致：\n got %+v\nwant %+v", got, want)
	}
}

// 契约：三个集合各自按键名升序且无重复，声明类型取自固定词表。
func TestCatalogIsSortedAndUnique(t *testing.T) {
	sortedKeys := func(name string, keys []string) {
		t.Helper()
		for i := 1; i < len(keys); i++ {
			if keys[i-1] >= keys[i] {
				t.Fatalf("%s 未按键名升序或含重复：%q 排在 %q 之后", name, keys[i], keys[i-1])
			}
		}
	}
	c := codex.Catalog()
	sortedKeys("DeclaredFlat", c.DeclaredFlat)
	turn := make([]string, len(c.DeclaredTurn))
	for i, field := range c.DeclaredTurn {
		if _, ok := catalogProbes[field.Kind]; !ok {
			t.Fatalf("%q 的声明类型 %q 不在契约词表内", field.Key, field.Kind)
		}
		turn[i] = field.Key
	}
	sortedKeys("DeclaredTurn", turn)
	sortedKeys("ObservedTurn", c.ObservedTurn)
}

// 分类入口与检查器逐键一致：清单内每个键按其类型构造载荷，报告分类等于分类入口；
// 清单外的键按原样比较，前缀、大小写变体和另一层的键都不算已列出。
func TestClassifyKeysAgreeWithInspector(t *testing.T) {
	turnField := func(key, value string) codex.Field {
		t.Helper()
		keyJSON, err := json.Marshal(key)
		if err != nil {
			t.Fatal(err)
		}
		report := codex.InspectTurn([]byte(`{`+string(keyJSON)+`:`+value+`}`), codex.Options{})
		if report.Code != "" || len(report.Fields) != 1 {
			t.Fatalf("InspectTurn(%q) = %+v", key, report)
		}
		return report.Fields[0]
	}
	flatField := func(key, value string) codex.Field {
		t.Helper()
		keyJSON, err := json.Marshal(key)
		if err != nil {
			t.Fatal(err)
		}
		report := codex.InspectRequest([]byte(`{"client_metadata":{`+string(keyJSON)+`:`+value+`}}`), codex.Options{})
		if report.Code != "" || len(report.Fields) == 0 {
			t.Fatalf("InspectRequest(%q) = %+v", key, report)
		}
		return report.Fields[0]
	}
	c := codex.Catalog()
	for _, f := range c.DeclaredTurn {
		classification, kind, listed := codex.ClassifyTurnKey(f.Key)
		if classification != "declared" || kind != f.Kind || !listed {
			t.Fatalf("ClassifyTurnKey(%q) = %q, %q, %v；应为 declared, %s, true", f.Key, classification, kind, listed, f.Kind)
		}
		if field := turnField(f.Key, catalogProbes[f.Kind]); field.Classification != "declared" || (f.Kind != "any" && field.Type != f.Kind) {
			t.Fatalf("检查器把 %q 报为 %+v；分类入口给出 %q, %q", f.Key, field, classification, kind)
		}
	}
	for _, key := range c.ObservedTurn {
		if classification, kind, listed := codex.ClassifyTurnKey(key); classification != "observed" || kind != "" || !listed {
			t.Fatalf("ClassifyTurnKey(%q) = %q, %q, %v；应为 observed, \"\", true", key, classification, kind, listed)
		}
		if field := turnField(key, `"probe"`); field.Classification != "observed" {
			t.Fatalf("检查器把观测键 %q 报为 %+v", key, field)
		}
	}
	for _, key := range c.DeclaredFlat {
		if classification, listed := codex.ClassifyFlatKey(key); classification != "declared" || !listed {
			t.Fatalf("ClassifyFlatKey(%q) = %q, %v；应为 declared, true", key, classification, listed)
		}
		value := `"probe"`
		if key == codex.Carrier {
			value = `"{}"` // 载体的值是内层对象文本
		}
		if field := flatField(key, value); field.Classification != "declared" {
			t.Fatalf("检查器把外层键 %q 报为 %+v", key, field)
		}
	}
	for _, key := range []string{"parent_response_id", codex.Carrier, "UI_locale", "ui_locale.", "a.b", ""} {
		if classification, kind, listed := codex.ClassifyTurnKey(key); classification != "unknown" || kind != "" || listed {
			t.Fatalf("ClassifyTurnKey(%q) = %q, %q, %v；应为 unknown, \"\", false", key, classification, kind, listed)
		}
		if field := turnField(key, `"probe"`); field.Classification != "unknown" {
			t.Fatalf("检查器把内层键 %q 报为 %+v", key, field)
		}
	}
	for _, key := range []string{"ui_locale", "request_kind", "workspaces", "UI_locale", "a.b", ""} {
		if classification, listed := codex.ClassifyFlatKey(key); classification != "unknown" || listed {
			t.Fatalf("ClassifyFlatKey(%q) = %q, %v；应为 unknown, false", key, classification, listed)
		}
		if field := flatField(key, `"probe"`); field.Classification != "unknown" {
			t.Fatalf("检查器把外层键 %q 报为 %+v", key, field)
		}
	}
}

// 分类入口只按清单分类，不读取载荷，也不做类型匹配；即使载荷类型不匹配，
// 分类结果仍是声明类型，而检查器返回 type_mismatch（spec/23）。
func TestClassifyDoesNotTypeMatchPayload(t *testing.T) {
	if classification, kind, listed := codex.ClassifyTurnKey("workspaces"); classification != "declared" || kind != "object" || !listed {
		t.Fatalf("ClassifyTurnKey(workspaces) = %q, %q, %v；应为 declared, object, true", classification, kind, listed)
	}
	if report := codex.InspectTurn([]byte(`{"workspaces":"wrong"}`), codex.Options{}); report.Code != "type_mismatch" {
		t.Fatalf("检查器应因类型不匹配报 type_mismatch：%+v", report)
	}
	if classification, listed := codex.ClassifyFlatKey(codex.Carrier); classification != "declared" || !listed {
		t.Fatalf("ClassifyFlatKey(Carrier) = %q, %v；应为 declared, true", classification, listed)
	}
	if report := codex.InspectRequest([]byte(`{"client_metadata":{"x-codex-turn-metadata":42}}`), codex.Options{}); report.Code != "type_mismatch" {
		t.Fatalf("检查器应因外层载体非字符串报 type_mismatch：%+v", report)
	}
}

// 共享语料中每条已解析报告的每个字段，分类入口都与报告一致。
func TestClassifyKeysAgreeWithCorpus(t *testing.T) {
	raw, err := os.ReadFile("../../../testdata/codex-metadata.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Expected struct {
			Status string        `json:"status"`
			Fields []codex.Field `json:"fields"`
		} `json:"expected"`
	}
	if err = json.Unmarshal(raw, &cases); err != nil || len(cases) == 0 {
		t.Fatalf("read corpus: %v", err)
	}
	checked := 0
	for _, tc := range cases {
		for _, field := range tc.Expected.Fields {
			checked++
			if tc.Expected.Status != "parsed" {
				t.Fatalf("非 parsed 报告不应带字段：%+v", field)
			}
			switch len(field.Path) {
			case 2:
				if classification, listed := codex.ClassifyFlatKey(field.Path[1]); classification != field.Classification || listed != (field.Classification != "unknown") {
					t.Fatalf("外层字段 %v 报告为 %q；ClassifyFlatKey 给出 %q, %v", field.Path, field.Classification, classification, listed)
				}
			case 3:
				classification, kind, listed := codex.ClassifyTurnKey(field.Path[2])
				if classification != field.Classification || listed != (field.Classification != "unknown") ||
					(classification == "declared" && kind != "any" && kind != field.Type) {
					t.Fatalf("内层字段 %v 报告为 %q %q；ClassifyTurnKey 给出 %q, %q, %v", field.Path, field.Classification, field.Type, classification, kind, listed)
				}
			default:
				t.Fatalf("意外的路径 %v", field.Path)
			}
		}
	}
	if checked == 0 {
		t.Fatal("语料中没有可核对的字段")
	}
}

// 值语义：改写返回值不影响后续读取、分类入口和检查器。
func TestCatalogReturnsValueCopies(t *testing.T) {
	want := expectedCatalog(t)
	mutated := codex.Catalog()
	if len(mutated.DeclaredFlat) > 0 {
		mutated.DeclaredFlat[0] = "tampered"
	}
	if len(mutated.DeclaredTurn) > 0 {
		mutated.DeclaredTurn[0] = codex.TurnField{Key: "tampered", Kind: "tampered"}
	}
	if len(mutated.ObservedTurn) > 0 {
		mutated.ObservedTurn[0] = "tampered"
	}
	if got := codex.Catalog(); !reflect.DeepEqual(got, want) {
		t.Fatalf("改写返回值影响了后续读取：%+v", got)
	}
	if key := want.ObservedTurn; len(key) > 0 {
		if classification, _, listed := codex.ClassifyTurnKey(key[0]); classification != "observed" || !listed {
			t.Fatalf("改写返回值影响了分类入口：%q, %v", classification, listed)
		}
		report := codex.InspectTurn([]byte(`{"`+key[0]+`":"probe"}`), codex.Options{})
		if len(report.Fields) != 1 || report.Fields[0].Classification != "observed" {
			t.Fatalf("改写返回值影响了检查器：%+v", report)
		}
	}
}

// 公开入口与检查器只读包内表，可并发调用。
func TestCatalogConcurrentUse(t *testing.T) {
	want := expectedCatalog(t)
	var wg sync.WaitGroup
	for worker := 0; worker < 8; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				c := codex.Catalog()
				if len(c.DeclaredFlat) > 0 {
					c.DeclaredFlat[0] = "tampered"
				}
				codex.ClassifyTurnKey("x-codex-turn-metadata")
				codex.ClassifyFlatKey("session_id")
				codex.InspectTurn([]byte(`{"workspaces":{}}`), codex.Options{})
			}
		}()
	}
	wg.Wait()
	if got := codex.Catalog(); !reflect.DeepEqual(got, want) {
		t.Fatalf("并发改写返回值影响了清单：%+v", got)
	}
}

// 载体键常量就是检查器解出的载体，且在两层分类不同：外层已声明，内层未知。
func TestCarrier(t *testing.T) {
	report := codex.InspectRequest([]byte(`{"client_metadata":{"x-codex-turn-metadata":"{\"request_kind\":\"turn\"}"}}`), codex.Options{})
	want := []string{"client_metadata", codex.Carrier, "request_kind"}
	if report.Code != "" || len(report.Fields) != 2 || !reflect.DeepEqual(report.Fields[1].Path, want) {
		t.Fatalf("检查器解出的内层路径应经过 Carrier：%+v", report)
	}
	if classification, listed := codex.ClassifyFlatKey(codex.Carrier); classification != "declared" || !listed {
		t.Fatalf("载体键在外层应为已声明：%q, %v", classification, listed)
	}
	if classification, kind, listed := codex.ClassifyTurnKey(codex.Carrier); classification != "unknown" || kind != "" || listed {
		t.Fatalf("载体键在内层应为未知：%q, %q, %v", classification, kind, listed)
	}
}
