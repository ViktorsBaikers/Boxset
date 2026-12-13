package auth

import (
	"errors"
	"testing"
)

func TestHouseholdAccountCreateReplay(t *testing.T) {
	s := sessionFixture(t, "owner")
	ensureCurrent(t, s.db)
	admin, _, _, err := s.Login(t.Context(), "owner", "correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	in := AccountCreate{RequestID: "req-create-member-1", Username: "member-one", Password: "synthetic-valid-password", Role: RoleMember}
	res, err := s.CreateAccount(t.Context(), ActorOf(admin), in, authority())
	if err != nil {
		t.Fatal(err)
	}
	if res.User.Username != "member-one" || res.User.Role != RoleMember || res.Replayed {
		t.Fatalf("create = %+v", res)
	}
	// Lost-acknowledgement replay: same RequestId and payload returns the
	// original acceptance and writes no second user.
	replay, err := s.CreateAccount(t.Context(), ActorOf(admin), in, authority())
	if err != nil {
		t.Fatal(err)
	}
	if !replay.Replayed || replay.User.ID != res.User.ID || replay.OperationID != res.OperationID {
		t.Fatalf("replay = %+v, want original %+v", replay, res)
	}
	// Same RequestId, changed password: conflict, no escape.
	changed := in
	changed.Password = "another-valid-password"
	if _, err := s.CreateAccount(t.Context(), ActorOf(admin), changed, authority()); !errors.Is(err, ErrAccountCreateConflict) {
		t.Fatalf("changed payload = %v, want ErrAccountCreateConflict", err)
	}
	// The created member holds no accounts:manage.
	member, _, _, err := s.Login(t.Context(), "member-one", "synthetic-valid-password")
	if err != nil {
		t.Fatal(err)
	}
	denied := AccountCreate{RequestID: "req-create-2", Username: "sneaky", Password: "synthetic-valid-password", Role: RoleAdmin}
	if _, err := s.CreateAccount(t.Context(), ActorOf(member), denied, authority()); !errors.Is(err, ErrForbidden) {
		t.Fatalf("member create = %v, want ErrForbidden", err)
	}
	// Bad role is refused before any write.
	bad := AccountCreate{RequestID: "req-create-3", Username: "nobody", Password: "synthetic-valid-password", Role: "root"}
	if _, err := s.CreateAccount(t.Context(), ActorOf(admin), bad, authority()); err == nil {
		t.Fatal("bad role accepted")
	}
}
