package library

import (
	"errors"
	"testing"
)

func TestValidateEverydayWorkQuery(t *testing.T) {
	for _, q := range []EverydayWorkQuery{
		{Group: "queue", Limit: 50},
		{Group: "history", Limit: 1, TitleID: 7},
		{Group: "blocklist", Limit: 500, After: 9},
	} {
		if err := ValidateEverydayWorkQuery(q); err != nil {
			t.Fatalf("valid query %+v: %v", q, err)
		}
	}
	for _, q := range []EverydayWorkQuery{
		{Group: "", Limit: 50},
		{Group: "everything", Limit: 50},
		{Group: "queue", Limit: 0},
		{Group: "queue", Limit: 501},
		{Group: "queue", Limit: 50, After: -1},
		{Group: "history", Limit: 50, TitleID: -1},
		{Group: "queue", Limit: 50, ReviewLimit: 501},
	} {
		if err := ValidateEverydayWorkQuery(q); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("invalid query %+v err = %v, want ErrInvalidInput", q, err)
		}
	}
}
