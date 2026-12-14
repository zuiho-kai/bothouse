package main

import (
	"reflect"
	"testing"

	"github.com/chenhg5/cc-connect/core"
)

func TestDSHModelRoutes(t *testing.T) {
	got := dshModelRoutes([]core.ModelOption{
		{Name: `["first","shared"]`, Alias: "Shared on first"},
		{Name: `["second","shared"]`},
		{Name: `["first","another"]`},
		{Name: "plain-model-id"},
	})
	want := []dshCatalogRoute{
		{Provider: "first", Name: "first", Models: []dshCatalogModel{{ID: "shared", Name: "Shared on first"}, {ID: "another", Name: "another"}}},
		{Provider: "second", Name: "second", Models: []dshCatalogModel{{ID: "shared", Name: "shared"}}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("model routes = %+v, want %+v", got, want)
	}
}
