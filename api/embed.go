// Package api carries the panel's API description (api/openapi.yaml) into
// the binary, so xcp-api can serve it to the API explorer (ADM-DEV-04).
package api

import (
	_ "embed"
	"encoding/json"
	"sync"

	"go.yaml.in/yaml/v3"
)

//go:embed openapi.yaml
var spec []byte

var (
	once    sync.Once
	asJSON  []byte
	jsonErr error
)

// JSON returns the API description as JSON.
func JSON() ([]byte, error) {
	once.Do(func() {
		var v any
		if jsonErr = yaml.Unmarshal(spec, &v); jsonErr == nil {
			asJSON, jsonErr = json.Marshal(v)
		}
	})
	return asJSON, jsonErr
}
