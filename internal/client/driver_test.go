package client

import "testing"

func TestSelectedIdentity(t *testing.T) {
	member := SelectedMember{ItemRef: ItemRef{ClientID: "qbit", ItemID: "abc"}, Name: "The Matrix.mkv", SizeBytes: 10}
	if member.ClientID != "qbit" || member.ItemID != "abc" || member.SizeBytes != 10 {
		t.Fatalf("member = %+v", member)
	}
	s := Submission{ReleaseKey: "r1", Title: "The Matrix", Protocol: ProtocolTorrent, ClientID: "qbit"}
	if s.Protocol != ProtocolTorrent {
		t.Fatalf("protocol = %q", s.Protocol)
	}
}
