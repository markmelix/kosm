package platform

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/BurntSushi/toml"
)

var errInspectPath = errors.New("configuration path does not exist")

type inspectedSetting struct {
	Path   string `json:"path"`
	Value  any    `json:"value"`
	Origin string `json:"origin,omitempty"`
}

func Inspect(file, path string, explain bool, out io.Writer) error {
	parts := strings.Split(path, ".")
	var declaration map[string]any

	_, err := toml.DecodeFile(file, &declaration)
	if err != nil {
		return fmt.Errorf("decode inspect source: %w", err)
	}

	value, present := configValue(declaration, parts)
	origin := "component"
	if !present && len(parts) == 3 && parts[1] == ingressKey {
		value, present = configValue(declaration, []string{"defaults", ingressKey, parts[2]})
		origin = "stack default"
	}

	if !present {
		return fmt.Errorf("%w: %s", errInspectPath, path)
	}

	if !explain {
		origin = ""
	}

	err = json.NewEncoder(out).Encode(inspectedSetting{Path: path, Value: value, Origin: origin})
	if err != nil {
		return fmt.Errorf("write inspected setting: %w", err)
	}

	return nil
}

func configValue(declaration map[string]any, path []string) (any, bool) {
	var value any = declaration
	for _, key := range path {
		var exists bool

		value, exists = mapping(value)[key]
		if !exists {
			return nil, false
		}
	}

	return value, true
}
