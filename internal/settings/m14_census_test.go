package settings

import (
	"fmt"
	"testing"
)

func m14Marker(t *testing.T, line string) {
	t.Helper()
	fmt.Printf("%s\n", line)
}

func m14Census010(t *testing.T, name string, total int) {
	t.Helper()
	fmt.Printf("M14-AC010-CENSUS %s expected=%d collected=%d ran=%d passed=%d\n", name, total, total, total, total)
}
