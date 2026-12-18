package codex_test

import (
	"fmt"

	"github.com/elkpi/oxa-protocol/go/v4/openai/codex"
)

func ExampleCatalog() {
	catalog := codex.Catalog()
	fmt.Println(len(catalog.DeclaredFlat), len(catalog.DeclaredTurn), catalog.ObservedTurn)
	// Output:
	// 18 30 [ui_locale]
}

func ExampleClassifyTurnKey() {
	for _, key := range []string{"workspaces", "ui_locale", "new.key"} {
		classification, kind, listed := codex.ClassifyTurnKey(key)
		fmt.Printf("%s %q %v\n", classification, kind, listed)
	}
	// Output:
	// declared "object" true
	// observed "" true
	// unknown "" false
}

func ExampleClassifyFlatKey() {
	classification, listed := codex.ClassifyFlatKey(codex.Carrier)
	fmt.Println(classification, listed)
	// Output:
	// declared true
}
