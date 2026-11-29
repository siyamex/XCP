package api

import (
	"encoding/json"
	"testing"
)

func TestJSON(t *testing.T) {
	b, err := JSON()
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		OpenAPI string         `json:"openapi"`
		Paths   map[string]any `json:"paths"`
	}
	if err := json.Unmarshal(b, &v); err != nil || v.OpenAPI == "" || len(v.Paths) < 100 {
		t.Fatalf("%s %d %v", v.OpenAPI, len(v.Paths), err)
	}
}
