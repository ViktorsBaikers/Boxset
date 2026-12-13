package collection_test

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/compat/collection"
)

// The represented-field inventory must cover every JSON field of
// the representation exactly: a field added to the structs without
// becoming represented (and bumping the revision) fails here.
func TestRepresentedInventoryComplete(t *testing.T) {
	data, err := os.ReadFile("../testdata/represented-fields.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Represented []struct {
			Field string `json:"field"`
		} `json:"represented"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	inventory := map[string]bool{}
	for _, r := range doc.Represented {
		inventory[r.Field] = true
	}
	want := map[string]bool{
		"titles[].wire_id": true, "titles[].metadata_id": true, "titles[].kind": true, "titles[].name": true,
		"titles[].slot.wire_id": true, "titles[].slot.key": true, "titles[].slot.label": true,
		"titles[].slot.profile": true, "titles[].slot.monitored": true, "titles[].slot.media_state": true,
		"titles[].slot.size_bytes": true, "titles[].slot.has_file": true,
		"titles[].slot.files[].wire_id": true, "titles[].slot.files[].root_key": true,
		"titles[].slot.files[].relative_path": true, "titles[].slot.files[].size_bytes": true,
		"titles[].slot.episodes[].wire_id": true, "titles[].slot.episodes[].season": true,
		"titles[].slot.episodes[].number": true, "titles[].slot.episodes[].monitored": true,
		"titles[].slot.episodes[].state": true, "titles[].slot.episodes[].size_bytes": true,
	}
	if !reflect.DeepEqual(inventory, want) {
		t.Fatalf("inventory = %v, want %v", inventory, want)
	}
	// Struct JSON tags must match the inventory names exactly.
	var checkTags func(prefix string, v any)
	checkTags = func(prefix string, v any) {
		typ := reflect.TypeOf(v)
		for i := range typ.NumField() {
			tag := typ.Field(i).Tag.Get("json")
			name := strings.Split(tag, ",")[0]
			field := typ.Field(i).Type
			full := prefix + name
			if field.Kind() == reflect.Slice {
				full += "[]"
			}
			switch field {
			case reflect.TypeOf(collection.RepresentedSlot{}):
				checkTags("titles[].slot.", collection.RepresentedSlot{})
			case reflect.TypeOf([]collection.RepresentedFile{}):
				checkTags("titles[].slot.files[].", collection.RepresentedFile{})
			case reflect.TypeOf([]collection.RepresentedEpisode{}):
				checkTags("titles[].slot.episodes[].", collection.RepresentedEpisode{})
			default:
				if !inventory[full] {
					t.Fatalf("represented struct field %s missing from inventory", full)
				}
			}
		}
	}
	checkTags("titles[].", collection.RepresentedTitle{})
}

func TestEncodeDeterministicRegardlessOfArrivalOrder(t *testing.T) {
	mk := func(wire int64) collection.RepresentedTitle {
		return collection.RepresentedTitle{
			WireID: wire, MetadataID: "tmdb:1", Kind: "movie", Name: "Example",
			Slot: collection.RepresentedSlot{
				WireID: wire + 100, Key: "uhd", Label: "4K", Profile: "any",
				Monitored: true, MediaState: "on_disk", SizeBytes: 10, HasFile: true,
				Files: []collection.RepresentedFile{
					{WireID: 3, RootKey: "r", RelativePath: "b.mkv", SizeBytes: 2},
					{WireID: 1, RootKey: "r", RelativePath: "a.mkv", SizeBytes: 1},
				},
				Episodes: []collection.RepresentedEpisode{
					{WireID: 9, Season: 1, Number: 2, Monitored: true, State: "live"},
					{WireID: 8, Season: 1, Number: 1, Monitored: false, State: "missing"},
				},
			},
		}
	}
	var a, b bytes.Buffer
	if err := collection.Encode(&a, []collection.RepresentedTitle{mk(1), mk(2)}); err != nil {
		t.Fatal(err)
	}
	if err := collection.Encode(&b, []collection.RepresentedTitle{mk(2), mk(1)}); err != nil {
		t.Fatal(err)
	}
	if a.String() != b.String() {
		t.Fatalf("encode order-dependent:\n%s\nvs\n%s", a.String(), b.String())
	}
	// Empty collection encodes as [], never null.
	var empty bytes.Buffer
	if err := collection.Encode(&empty, nil); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(empty.String()) != "[]" {
		t.Fatalf("empty encode = %q, want []", empty.String())
	}
}
