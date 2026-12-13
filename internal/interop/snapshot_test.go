package interop

import "testing"

func TestMembershipSnapshotCompleteOnly(t *testing.T) {
	rows := []MemberRow{{SourceID: "2", Present: true, Monitored: true}, {SourceID: "1", Present: true}}
	snap, err := BuildMembershipSnapshot("src", rows, true)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Rows[0].SourceID != "1" || len(snap.Digest) != 64 || !snap.Complete {
		t.Fatalf("snap = %+v", snap)
	}
	again, _ := BuildMembershipSnapshot("src", rows, true)
	if again.Digest != snap.Digest {
		t.Fatal("digest unstable")
	}
	if _, err := BuildMembershipSnapshot("src", rows, false); err == nil {
		t.Fatal("partial roster admitted as complete")
	}
	if _, err := BuildMembershipSnapshot("src", []MemberRow{{SourceID: "1"}, {SourceID: "1"}}, true); err == nil {
		t.Fatal("duplicate source admitted")
	}
	if _, err := BuildMembershipSnapshot("src", []MemberRow{{SourceID: ""}}, true); err == nil {
		t.Fatal("empty source id admitted")
	}
}
