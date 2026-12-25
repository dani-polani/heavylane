package config

import (
	"fmt"
	"strconv"
	"strings"
)

// Size is a number of bytes, written as "512M" or "12G".
type Size int64

func (size *Size) UnmarshalText(text []byte) error {
	units := map[string]int64{"M": 1 << 20, "G": 1 << 30}
	for suffix, unit := range units {
		if digits, found := strings.CutSuffix(string(text), suffix); found {
			count, err := strconv.ParseInt(digits, 10, 64)
			if err == nil && count > 0 {
				*size = Size(count * unit)
				return nil
			}
		}
	}
	return fmt.Errorf("size %q: want a whole number with M or G, such as 12G", text)
}

func (size Size) String() string { return FormatSize(int64(size)) }

func (size Size) MarshalText() ([]byte, error) { return []byte(size.String()), nil }

// FormatSize writes bytes the way a person compares them: "850M", "2.1G".
func FormatSize(bytes int64) string {
	if bytes < 1<<30 {
		return fmt.Sprintf("%dM", bytes>>20)
	}
	return strings.TrimSuffix(fmt.Sprintf("%.1f", float64(bytes)/(1<<30)), ".0") + "G"
}
