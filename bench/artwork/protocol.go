// Command artwork is the bounded measurement protocol for the assembled
// artwork path (T12). It consumes only separately admitted current
// production records: without them it refuses, loudly, instead of
// manufacturing a pass from fixtures, labels or elapsed wall time in a
// laboratory. --self-check exercises the codec on synthetic records and
// claims nothing about production.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// Production bounds from AC-008. A record outside any bound is a revisit
// trigger, not a pass.
const (
	MaxPairSeconds = 1.0
	MaxBlankMillis = 300.0
	MaxIdleSeconds = 30.0
	MaxRecordBytes = 64 << 10
	MaxRecords     = 4096
)

// Record is one admitted production measurement observation.
type Record struct {
	PairSeconds    float64 `json:"pairSeconds"`
	BlankMillis    float64 `json:"blankMillis"`
	IdleSeconds    float64 `json:"idleSeconds"`
	MemoryBytes    int64   `json:"memoryBytes"`
	CPUCoreSeconds float64 `json:"cpuCoreSeconds"`
	ProgressUnits  int64   `json:"progressUnits"`
}

// ErrIneligible is the refusal for records that cannot support a
// production claim (missing, malformed, over-bound or absent).
var ErrIneligible = errors.New("artwork-bench: production records ineligible")

// Validate checks the closed production bounds over decoded records.
func Validate(records []Record) error {
	if len(records) == 0 {
		return fmt.Errorf("%w: no records", ErrIneligible)
	}
	if len(records) > MaxRecords {
		return fmt.Errorf("%w: %d records over cap %d", ErrIneligible, len(records), MaxRecords)
	}
	for i, r := range records {
		switch {
		case r.PairSeconds < 0 || r.PairSeconds > MaxPairSeconds:
			return fmt.Errorf("%w: record %d pairSeconds %v over %v (revisit)", ErrIneligible, i, r.PairSeconds, MaxPairSeconds)
		case r.BlankMillis < 0 || r.BlankMillis > MaxBlankMillis:
			return fmt.Errorf("%w: record %d blankMillis %v over %v (revisit)", ErrIneligible, i, r.BlankMillis, MaxBlankMillis)
		case r.IdleSeconds < 0 || r.IdleSeconds > MaxIdleSeconds:
			return fmt.Errorf("%w: record %d idleSeconds %v over %v (revisit)", ErrIneligible, i, r.IdleSeconds, MaxIdleSeconds)
		case r.MemoryBytes <= 0:
			return fmt.Errorf("%w: record %d memoryBytes %d not positive", ErrIneligible, i, r.MemoryBytes)
		case r.CPUCoreSeconds < 0:
			return fmt.Errorf("%w: record %d cpuCoreSeconds %v negative", ErrIneligible, i, r.CPUCoreSeconds)
		case r.ProgressUnits <= 0:
			return fmt.Errorf("%w: record %d progressUnits %d not positive (quiet no-progress cannot pass)", ErrIneligible, i, r.ProgressUnits)
		}
	}
	return nil
}

// Encode serialises records under the byte cap.
func Encode(records []Record) ([]byte, error) {
	data, err := json.Marshal(records)
	if err != nil {
		return nil, err
	}
	if len(data) > MaxRecordBytes {
		return nil, fmt.Errorf("%w: encoded %d bytes over cap %d", ErrIneligible, len(data), MaxRecordBytes)
	}
	return data, nil
}

// Decode parses records under the byte cap and validates the bounds.
func Decode(data []byte) ([]Record, error) {
	if len(data) == 0 || len(data) > MaxRecordBytes {
		return nil, fmt.Errorf("%w: %d bytes outside 1..%d", ErrIneligible, len(data), MaxRecordBytes)
	}
	var records []Record
	dec := json.NewDecoder(strings.NewReader(string(data)))
	if err := dec.Decode(&records); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrIneligible, err)
	}
	if err := Validate(records); err != nil {
		return nil, err
	}
	return records, nil
}
