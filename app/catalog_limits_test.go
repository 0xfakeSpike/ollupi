package app

import (
	"testing"

	"github.com/0xfakeSpike/ollupi/account"
	"github.com/0xfakeSpike/ollupi/pkg/llm"
)

func TestCatalogAutomaticLimits(t *testing.T) {
	f := setup(t)
	p := account.ModelProvider{ID: "local", API: account.OpenAI, Models: []account.ProviderModel{
		{Name: "unknown"},
		{Name: "small", Limits: llm.Limits{Context: 16384}},
		{Name: "large", Limits: llm.Limits{Context: 1000000}},
		{Name: "fixed", Limits: llm.Limits{Context: 131072, Output: 8192}},
	}}
	if err := f.a.SetCatalog(t.Context(), []account.ModelProvider{p}); err != nil {
		t.Fatal(err)
	}
	got, _, err := f.a.Catalog(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []llm.Limits{{Context: 128000, Output: 8192}, {Context: 16384, Output: 4096}, {Context: 1000000, Output: 8192}, {Context: 131072, Output: 8192}} {
		if l := got[0].Models[i].Limits; l.WithDefaults() != want || (i != 3 && l.Output != 0) {
			t.Errorf("model %d: %+v want %+v", i, l, want)
		}
	}
	if p.Models[0].Limits != (llm.Limits{}) {
		t.Fatal("updated caller's model")
	}
	p.Models[0].Limits.Output = -1
	if f.a.SetCatalog(t.Context(), []account.ModelProvider{p}) == nil {
		t.Fatal("accepted negative output cap")
	}
}
