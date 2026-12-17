package codex

import "testing"

// spec/23：include_ui_locale 只提取 ui_locale。observed 集合用于分类，新增
// observed 键不得被当成界面语言提取。
func TestIsUILocale(t *testing.T) {
	if !isUILocale("ui_locale") {
		t.Fatal("ui_locale must be extractable")
	}
	for _, key := range []string{"ui_language", "locale", "ui_locale_extra", ""} {
		if isUILocale(key) {
			t.Fatalf("%q must not be extractable", key)
		}
	}
}
