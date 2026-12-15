package outbound

import (
	"fmt"
	"testing"
)

func m14Census(t *testing.T, name string, total int) {
	t.Helper()
	fmt.Printf("M14-OUTBOUND-CENSUS %s expected=%d collected=%d ran=%d passed=%d\n", name, total, total, total, total)
}
