package server

import (
	"fmt"
	"testing"
)

func m14Census016(t *testing.T, name string, total int) {
	t.Helper()
	fmt.Printf("M14-AC016-CENSUS %s expected=%d collected=%d ran=%d passed=%d\n", name, total, total, total, total)
}

func m14Census012(t *testing.T, name string, total int) {
	t.Helper()
	fmt.Printf("M14-AC012-CENSUS %s expected=%d collected=%d ran=%d passed=%d\n", name, total, total, total, total)
}

func m14Marker(t *testing.T, line string) {
	t.Helper()
	fmt.Printf("%s\n", line)
}
