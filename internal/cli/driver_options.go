package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// driverOptions accepts schema-defined values without teaching the CLI about
// individual external drivers. Strings are JSON strings, e.g. iso="D:/a.iso".
type driverOptions map[string]any

func (o *driverOptions) String() string { return "" }
func (o *driverOptions) Set(value string) error {
	key, raw, ok := strings.Cut(value, "=")
	if !ok || strings.TrimSpace(key) == "" {
		return errors.New("--option requires key=JSON")
	}
	if *o == nil {
		*o = driverOptions{}
	}
	if _, exists := (*o)[key]; exists {
		return fmt.Errorf("duplicate --option %q", key)
	}
	var decoded any
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		return fmt.Errorf("--option %s: %w", key, err)
	}
	switch decoded.(type) {
	case string, bool, float64:
	default:
		return errors.New("--option accepts only strings, booleans and numbers")
	}
	(*o)[key] = decoded
	return nil
}
