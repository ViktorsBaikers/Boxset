package main

import (
	"fmt"
	"os"
)

// main refuses production claims without admitted production records.
// --self-check exercises the codec on synthetic records only and prints
// that it is a self-check, never a production PASS.
func main() {
	args := os.Args[1:]
	if len(args) == 1 && args[0] == "--self-check" {
		records := []Record{{PairSeconds: 0.5, BlankMillis: 120, IdleSeconds: 12, MemoryBytes: 1 << 26, CPUCoreSeconds: 0.25, ProgressUnits: 4}}
		data, err := Encode(records)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		if _, err := Decode(data); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		fmt.Println("ARTWORK-BENCH SELF-CHECK PASS (synthetic records; no production claim)")
		return
	}
	if len(args) != 1 {
		fmt.Fprintln(os.Stderr, "artwork-bench: production records not admitted (pass an admitted record file); revisit, not success")
		os.Exit(2)
	}
	data, err := os.ReadFile(args[0])
	if err != nil {
		fmt.Fprintf(os.Stderr, "%v: %v (revisit, not success)\n", ErrIneligible, err)
		os.Exit(2)
	}
	records, err := Decode(data)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%v (revisit, not success)\n", err)
		os.Exit(2)
	}
	fmt.Printf("ARTWORK-BENCH PRODUCTION RECORDS=%d BOUNDS=PASS\n", len(records))
}
