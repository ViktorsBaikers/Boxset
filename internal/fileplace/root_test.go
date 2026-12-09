package fileplace

import "testing"

func TestInside(t *testing.T) {
	cases := []struct {
		folder, dest string
		want         bool
	}{
		{"The Matrix (1999)", "The Matrix (1999)/The Matrix.mkv", true},
		{"The Matrix (1999)", "The Matrix (1999)/Sub/Extra.mkv", true},
		{"The Matrix (1999)", "The Matrix (1999)", true},
		{"The Matrix (1999)", "The Matrix Reloaded/The Matrix.mkv", false},
		{"The Matrix (1999)", "The Matrix (1999)/../escape.mkv", false},
		{"The Matrix (1999)", "The Matrix (1999)/Sub/../../escape.mkv", false},
		{"The Matrix (1999)", "The Matrix (1999)/Sub/./Extra.mkv", false},
		{"The Matrix (1999)", `The Matrix (1999)\Sub\..\escape.mkv`, false},
		{"The Matrix (1999)", `The Matrix (1999)\Sub\Extra.mkv`, true},
		{"The Matrix (1999)", "/The Matrix (1999)/x.mkv", false},
		{"", "a.mkv", true},
		{"", "sub/../a.mkv", false},
		{"", "../a.mkv", false},
		{"", `\a.mkv`, false},
	}
	for _, c := range cases {
		if got := Inside(c.folder, c.dest); got != c.want {
			t.Errorf("Inside(%q, %q) = %v, want %v", c.folder, c.dest, got, c.want)
		}
	}
}

// TestRootValues proves the lexical containment guard used before a rooted
// placement opens the root; the physical owner still never trusts a string.
func TestRootValues(t *testing.T) {
	TestInside(t)
}

// TestRootInodeProbe proves inode identity is claimed only when the probe link
// reports the same device and inode.
func TestRootInodeProbe(t *testing.T) {
	reg, _ := testRegistry(t)
	obs, err := reg.ObserveRoot(t.Context(), "media")
	if err != nil {
		t.Fatal(err)
	}
	if obs.Hardlink != "supported" {
		t.Skip("root does not support hardlinks")
	}
	if !obs.InodeStable {
		t.Fatal("a same-inode hardlink probe reported an unstable root")
	}
}
