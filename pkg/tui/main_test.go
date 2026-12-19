package tui

import (
	"context"
	"os"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
)

func TestMain(m *testing.M) {
	// Never inherit an ambient home: these tests drive the real terminal path,
	// which can migrate the user's state DB and wait on its write lock. Override
	// even a non-empty value; a test needing another home uses t.Setenv.
	home, err := os.MkdirTemp("", "forebrain-tui-tests-home-")
	if err != nil {
		panic(err)
	}
	if err := os.Setenv("FOREBRAIN_HOME", home); err != nil {
		_ = os.RemoveAll(home)
		panic(err)
	}

	// A selection released in a test copies like a real one; keep it off the
	// system clipboard of the machine running the suite.
	clipboardWriteText = func(context.Context, string) error { return nil }
	if data, err := llm.RepoModelsJSONForTest(); err == nil {
		if cat, err := llm.Parse(data); err == nil {
			llm.SetGlobalCatalogForTest(cat)
		}
	}
	code := m.Run()
	_ = os.RemoveAll(home)
	os.Exit(code)
}
